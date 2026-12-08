package utils

import (
	"crypto/rand"
	"crypto/subtle"
	"errors"
	"math/big"
	"strings"
	"sync"

	"golang.org/x/crypto/bcrypt"
)

const (
	// bcryptCost 口令慢哈希工作因子（12 在常规 CPU 上耗时约 100~200ms，有效减缓在线与离线爆破）。
	bcryptCost = 12
	// defaultSeedAdminHash 对应 0002_seed_data.sql 默认超管初始密码的前端三重 MD5 值，仅用于启动弱口令告警检测。
	defaultSeedAdminHash = "105dad91250a07b716d6a714a3e676b8"
)

var (
	dummyHashOnce sync.Once
	dummyHash     []byte
)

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

// VerifyDummyPassword 在账号不存在或命中歧义时执行一次空转 bcrypt 校验，抹平耗时差异。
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

// HashPassword 对入库口令使用随机盐执行 bcrypt 慢哈希。
// 前端提交的三重 MD5 串经本函数二次加盐哈希后入库，即使数据库泄漏也无法被直接用于 Pass-the-Hash。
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

// VerifyPassword 校验提交的口令是否与库内摘要匹配。
//   - 若库内已是 bcrypt（$2a$/$2b$/$2y$），走 bcrypt 校验，返回 needUpgrade=false；
//   - 若库内仍是升级前的 32 位定长 MD5 串，走常量时间比对（防时序侧信道），通过后返回 needUpgrade=true 供调用方原地升级为 bcrypt。
func VerifyPassword(stored, submitted string) (ok bool, needUpgrade bool) {
	if stored == "" || submitted == "" {
		return false, false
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

// IsDefaultSeedPassword 检测管理员摘要是否仍对应 0002_seed_data.sql 初始默认密码，用于启动安全告警。
func IsDefaultSeedPassword(stored string) bool {
	ok, _ := VerifyPassword(stored, defaultSeedAdminHash)
	return ok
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
