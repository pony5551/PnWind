package utils

import (
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/gofiber/fiber/v3"
	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const (
	// bcryptCost 兼容老客户端 3×MD5 时的慢哈希工作因子。
	bcryptCost = 12

	// Argon2id 参数（遵循 OWASP 交互登录推荐：64 MiB 内存、3 轮迭代、2 线程并行、16B 盐、32B 输出）。
	argon2Time    uint32 = 3
	argon2Memory  uint32 = 64 * 1024 // KiB
	argon2Threads uint8  = 2
	argon2SaltLen        = 16
	argon2KeyLen  uint32 = 32

	// Argon2id 全局并发度护栏默认边界：单次计算瞬时分配 64 MiB，将并发上限约束在 [2, 8]（128~512 MiB 峰值），
	// 防止分布式并发登录洪峰在低配容器上瞬间打爆内存（OOM Kill）。
	argon2MinConcurrent = 2
	argon2MaxConcurrent = 8

	// 口令传输模式常量与请求头名（4B 可协商双轨协议）。
	PwdModeLegacyMD5 = "md5x3"
	PwdModePlain     = "plain"
	HeaderPwdMode    = "X-Pwd-Mode"
)

var (
	dummyHashOnce     sync.Once
	dummyHash         []byte
	allowLegacyMD5    atomic.Bool
	lastPlainWarnUnix atomic.Int64
	// argon2SemPtr 指向当前生效的 Argon2id 并发度有界信号量；通过局部快照配对申请与释放，确保运行期动态调整无死锁。
	argon2SemPtr atomic.Pointer[chan struct{}]
)

func defaultArgon2MaxConcurrent() int {
	n := runtime.GOMAXPROCS(0)
	if n < argon2MinConcurrent {
		return argon2MinConcurrent
	}
	if n > argon2MaxConcurrent {
		return argon2MaxConcurrent
	}
	return n
}

// SetArgon2MaxConcurrent 动态设置进程内同时执行 Argon2id 慢哈希的最大并发数（防止并发登录瞬时内存放大导致 OOM）。
// 传入 <= 0 时恢复为按 CPU 核数自动计算的默认值（[2, 8]）。并发安全：替换信号量不影响已在执行中的配对释放。
func SetArgon2MaxConcurrent(limit int) {
	if limit <= 0 {
		limit = defaultArgon2MaxConcurrent()
	}
	ch := make(chan struct{}, limit)
	argon2SemPtr.Store(&ch)
}

// Argon2MaxConcurrent 返回当前生效的 Argon2id 最大并发槽位数。
func Argon2MaxConcurrent() int {
	return cap(getArgon2Sem())
}

func getArgon2Sem() chan struct{} {
	if ptr := argon2SemPtr.Load(); ptr != nil && *ptr != nil {
		return *ptr
	}
	ch := make(chan struct{}, defaultArgon2MaxConcurrent())
	if argon2SemPtr.CompareAndSwap(nil, &ch) {
		return ch
	}
	return *argon2SemPtr.Load()
}

// deriveArgon2IDKey 在有界并发信号量保护下执行 argon2.IDKey，严格限制同一时刻驻留内存的 64 MiB 哈希工作区总数。
func deriveArgon2IDKey(password, salt []byte, iterations, memory uint32, parallelism uint8, keyLen uint32) []byte {
	sem := getArgon2Sem()
	sem <- struct{}{}
	defer func() { <-sem }()
	return argon2.IDKey(password, salt, iterations, memory, parallelism, keyLen)
}

func init() {
	// 默认兼容传统 3×MD5 客户端以便平滑迁移；可通过配置 PwdAllowLegacyMD5=false 关闭
	allowLegacyMD5.Store(true)
	SetArgon2MaxConcurrent(0)
}

// IsLegacyMD5Allowed 返回当前是否允许未升级的账号通过传统 3×MD5 协议登录。
func IsLegacyMD5Allowed() bool {
	return allowLegacyMD5.Load()
}

// SetAllowLegacyMD5 设置是否允许传统 3×MD5 客户端协议（已升级为 Argon2id 的账号始终拒绝降级）。
func SetAllowLegacyMD5(allow bool) {
	allowLegacyMD5.Store(allow)
}

// ParsePasswordMode 解析客户端声明的口令传输模式（请求头或请求体显式传 plain 时返回 PwdModePlain，否则兼容 PwdModeLegacyMD5）。
func ParsePasswordMode(headerVal, bodyMode string) string {
	if strings.EqualFold(strings.TrimSpace(headerVal), PwdModePlain) ||
		strings.EqualFold(strings.TrimSpace(bodyMode), PwdModePlain) {
		return PwdModePlain
	}
	return PwdModeLegacyMD5
}

// PasswordModeFromCtx 从 Fiber 请求头与可选请求体字段解析口令传输模式；
// 当非本机环回请求通过明文 HTTP 使用 plain 模式时，按每 10 分钟最多一次输出安全告警。
func PasswordModeFromCtx(ctx fiber.Ctx, bodyMode string) string {
	headerVal := ""
	if ctx != nil {
		headerVal = ctx.Get(HeaderPwdMode)
	}
	mode := ParsePasswordMode(headerVal, bodyMode)
	if mode == PwdModePlain && ctx != nil {
		warnPlaintextOverHTTP(ctx)
	}
	return mode
}

func warnPlaintextOverHTTP(ctx fiber.Ctx) {
	proto, _, _ := strings.Cut(ctx.Get(fiber.HeaderXForwardedProto), ",")
	if ctx.Secure() || strings.EqualFold(strings.TrimSpace(proto), "https") {
		return
	}
	ip := strings.TrimSpace(ctx.IP())
	if ip == "" || database.IsLoopbackHost(ip) {
		return
	}
	now := time.Now().Unix()
	prev := lastPlainWarnUnix.Load()
	if now-prev >= 600 && lastPlainWarnUnix.CompareAndSwap(prev, now) {
		log.Warnf("安全告警：检测到来自非本机地址 %s 的明文 HTTP 请求使用 X-Pwd-Mode=plain，生产环境请务必在反向代理或入口层强制开启 HTTPS", ip)
	}
}

// getDummyHash 延迟生成一次合法的 bcrypt 占位哈希，用于用户不存在时平衡登录校验耗时（防账号枚举时序侧信道）。
func getDummyHash() []byte {
	dummyHashOnce.Do(func() {
		h, err := bcrypt.GenerateFromPassword([]byte("pnwind-dummy-timing-guard-placeholder"), bcryptCost)
		if err == nil {
			dummyHash = h
		}
	})
	return dummyHash
}

// VerifyDummyPassword 在账号不存在或命中歧义时执行一次空转慢哈希校验，抹平耗时差异。
func VerifyDummyPassword(submitted string) {
	if h := getDummyHash(); len(h) > 0 {
		_ = bcrypt.CompareHashAndPassword(h, []byte(submitted))
	}
}

// IsBcryptHash 判断数据库存储的口令摘要是否已经是 bcrypt 格式。
func IsBcryptHash(stored string) bool {
	return strings.HasPrefix(stored, "$2a$") ||
		strings.HasPrefix(stored, "$2b$") ||
		strings.HasPrefix(stored, "$2y$")
}

// IsArgon2idHash 判断数据库存储的口令摘要是否已经是 PHC 标准 Argon2id 格式。
func IsArgon2idHash(stored string) bool {
	return strings.HasPrefix(stored, "$argon2id$")
}

// IsModernHash 判断口令摘要是否已采用慢哈希（Argon2id 或 bcrypt）。
func IsModernHash(stored string) bool {
	return IsArgon2idHash(stored) || IsBcryptHash(stored)
}

// MD5x3 计算明文口令的三重小写十六进制 MD5（仅用于服务端对存量 bcrypt(md5³)/32 位 MD5 摘要做无感原地升级校验）。
func MD5x3(raw string) string {
	sum1 := md5.Sum([]byte(raw))
	s1 := hex.EncodeToString(sum1[:])
	sum2 := md5.Sum([]byte(s1))
	s2 := hex.EncodeToString(sum2[:])
	sum3 := md5.Sum([]byte(s2))
	return hex.EncodeToString(sum3[:])
}

// HashPasswordArgon2id 使用随机盐和 Argon2id（PHC 标准格式）对明文口令执行慢哈希。
// 无 bcrypt 的 72 字节截断限制，推荐作为所有新客户端（plain 模式）的默认入库格式。
func HashPasswordArgon2id(raw string) (string, error) {
	if len(raw) == 0 || len(raw) > 256 {
		return "", errors.New("口令长度不合法（须为 1~256 字节）")
	}
	salt := make([]byte, argon2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("生成口令随机盐失败: %w", err)
	}
	key := deriveArgon2IDKey([]byte(raw), salt, argon2Time, argon2Memory, argon2Threads, argon2KeyLen)
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version,
		argon2Memory,
		argon2Time,
		argon2Threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	), nil
}

func verifyArgon2id(stored, raw string) bool {
	parts := strings.Split(stored, "$")
	// 合法格式：["", "argon2id", "v=19", "m=...,t=...,p=...", "<salt>", "<hash>"]
	if len(parts) != 6 || parts[1] != "argon2id" {
		return false
	}
	var version int
	if _, err := fmt.Sscanf(parts[2], "v=%d", &version); err != nil || version != argon2.Version {
		return false
	}
	var memory, iterations uint32
	var parallelism uint8
	if _, err := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &memory, &iterations, &parallelism); err != nil {
		return false
	}
	if memory == 0 || memory > 1024*1024 || iterations == 0 || iterations > 32 || parallelism == 0 || parallelism > 16 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[4])
	if err != nil || len(salt) < 8 {
		return false
	}
	wantHash, err := base64.RawStdEncoding.DecodeString(parts[5])
	if err != nil || len(wantHash) < 16 || len(wantHash) > 128 {
		return false
	}
	gotHash := deriveArgon2IDKey([]byte(raw), salt, iterations, memory, parallelism, uint32(len(wantHash)))
	return subtle.ConstantTimeCompare(gotHash, wantHash) == 1
}

// HashPassword 对入库口令使用随机盐执行 bcrypt 慢哈希（保留供兼容 3×MD5 路径与既有调用方使用）。
func HashPassword(submitted string) (string, error) {
	if len(submitted) == 0 || len(submitted) > 72 {
		return "", errors.New("口令长度不合法（须为 1~72 字节）")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(submitted), bcryptCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// HashPasswordForMode 按协议模式选择慢哈希算法：plain 模式用 Argon2id，兼容模式用 bcrypt。
func HashPasswordForMode(submitted, mode string) (string, error) {
	if mode == PwdModePlain {
		return HashPasswordArgon2id(submitted)
	}
	return HashPassword(submitted)
}

// VerifyPassword 校验提交的口令是否与库内摘要匹配（兼容 Argon2id、bcrypt 与升级前 32 位定长 MD5）。
func VerifyPassword(stored, submitted string) (ok bool, needUpgrade bool) {
	if stored == "" || submitted == "" {
		return false, false
	}
	if IsArgon2idHash(stored) {
		return verifyArgon2id(stored, submitted), false
	}
	if IsBcryptHash(stored) {
		return bcrypt.CompareHashAndPassword([]byte(stored), []byte(submitted)) == nil, false
	}
	if len(stored) == 32 && len(submitted) == 32 &&
		subtle.ConstantTimeCompare([]byte(stored), []byte(submitted)) == 1 {
		return true, true
	}
	return false, false
}

// VerifyPasswordForMode 按双轨口令协议核验口令，并返回是否需要原地升级以及是否因降级/停用兼容协议而拒收：
//   - 库内已是 Argon2id：仅接受 plain 模式；若收到 md5x3 模式直接拒绝降级（downgradeRejected=true）。
//   - 库内是 bcrypt(md5³)：plain 模式在服务端计算 MD5x3(raw) 核对，通过后返回 needUpgrade=true 以静默升级为 Argon2id；
//     md5x3 模式仅在 IsLegacyMD5Allowed() 为真时放行。
//   - 库内是升级前 32 位 MD5：plain 模式计算 MD5x3(raw) 常量时间比对，通过后返回 needUpgrade=true 升级为 Argon2id；
//     md5x3 模式在兼容开启时常量时间比对并通过后升级为 bcrypt。
func VerifyPasswordForMode(stored, submitted, mode string) (ok bool, needUpgrade bool, downgradeRejected bool) {
	if stored == "" || submitted == "" {
		return false, false, false
	}
	if IsArgon2idHash(stored) {
		if mode != PwdModePlain {
			return false, false, true
		}
		return verifyArgon2id(stored, submitted), false, false
	}
	if IsBcryptHash(stored) {
		if mode == PwdModePlain {
			digest := MD5x3(submitted)
			if bcrypt.CompareHashAndPassword([]byte(stored), []byte(digest)) == nil {
				return true, true, false
			}
			return false, false, false
		}
		if !IsLegacyMD5Allowed() {
			return false, false, true
		}
		return bcrypt.CompareHashAndPassword([]byte(stored), []byte(submitted)) == nil, false, false
	}
	if len(stored) == 32 {
		if mode == PwdModePlain {
			digest := MD5x3(submitted)
			if subtle.ConstantTimeCompare([]byte(stored), []byte(digest)) == 1 {
				return true, true, false
			}
			return false, false, false
		}
		if !IsLegacyMD5Allowed() {
			return false, false, true
		}
		if len(submitted) == 32 && subtle.ConstantTimeCompare([]byte(stored), []byte(submitted)) == 1 {
			return true, true, false
		}
	}
	return false, false, false
}

// ValidatePasswordInput 按协议模式校验设置/修改新口令时的输入格式与复杂度：
//   - plain 模式：长度 8~128 字符，至少包含字母、数字或特殊字符中的两种；
//   - md5x3 兼容模式：须为 32 位十六进制摘要串。
func ValidatePasswordInput(submitted, mode string) error {
	if mode == PwdModePlain {
		runes := []rune(submitted)
		if len(runes) < 8 || len(runes) > 128 {
			return errors.New("密码长度须为 8~128 个字符")
		}
		var hasLetter, hasDigit, hasOther bool
		for _, r := range runes {
			switch {
			case unicode.IsLetter(r):
				hasLetter = true
			case unicode.IsDigit(r):
				hasDigit = true
			case !unicode.IsSpace(r):
				hasOther = true
			}
		}
		classes := 0
		if hasLetter {
			classes++
		}
		if hasDigit {
			classes++
		}
		if hasOther {
			classes++
		}
		if classes < 2 {
			return errors.New("密码至少需包含字母、数字或特殊字符中的两种")
		}
		return nil
	}
	if len(submitted) != 32 {
		return errors.New("密码摘要格式不正确")
	}
	for i := 0; i < len(submitted); i++ {
		c := submitted[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return errors.New("密码摘要格式不正确")
		}
	}
	return nil
}

// RandomPassword 使用密码学安全随机源 crypto/rand 生成高熵随机口令（避开易混淆字符 0/O/1/l/I）。
func RandomPassword(length int) (string, error) {
	if length < 8 {
		length = 16
	}
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZabcdefghijkmnopqrstuvwxyz23456789!@#$%^&*"
	buf := make([]byte, length)
	maxIdx := big.NewInt(int64(len(alphabet)))
	for i := range buf {
		n, err := rand.Int(rand.Reader, maxIdx)
		if err != nil {
			return "", err
		}
		buf[i] = alphabet[n.Int64()]
	}
	return string(buf), nil
}
