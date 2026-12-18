package authservice

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"sync"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/utils"
)

// 两步验证码：RFC 6238 的 TOTP，SHA1、6 位、30 秒一步。手机上的验证器（Google Authenticator 等）默认就是这一组参数。
// 管理员的个人中心开、关两步验证，登录时验验证码，都调这里（TotpCheck）；页面在 sysauth。
const totpStep = 30 // 秒

// TotpIssuer 两步验证签发方标识（显示在手机验证器中），默认 "PnWind"；上层应用可在启动装配（main.go）中按项目名称覆盖。
var TotpIssuer = "PnWind"

// totpEncoding 密钥的写法：base32、不带填充，验证器扫码、手输都认
var totpEncoding = base32.StdEncoding.WithPadding(base32.NoPadding)

// NewTotpSecret 新的两步验证密钥：20 字节随机数（RFC 4226 推荐的长度）的 base32，32 个字符
func NewTotpSecret() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return totpEncoding.EncodeToString(b)
}

// TotpURL 给验证器扫码的地址：otpauth://totp/<TotpIssuer>:<用户名>?secret=…&issuer=<TotpIssuer>
func TotpURL(username, secret string) string {
	return "otpauth://totp/" + url.PathEscape(TotpIssuer) + ":" + url.PathEscape(username) +
		"?secret=" + secret + "&issuer=" + url.QueryEscape(TotpIssuer)
}

// totpMatch 验证码对上了哪一个时间步：前后各容一步（共 90 秒），手机和服务器的时钟差一点也能过。
// 三步都算、用 subtle.ConstantTimeCompare 比较；几步同时对上（极少见）取最后一步。
// 只管码对不对；失败计数、同一步只认一次由 TotpCheck 管，验验证码一律走它，不直接调这里。
func totpMatch(secret, code string, now time.Time) (int64, bool) {
	if len(code) != 6 {
		return 0, false
	}
	key, err := totpEncoding.DecodeString(secret)
	if err != nil || len(key) == 0 {
		return 0, false
	}
	cur := now.Unix() / totpStep
	var step int64
	for d := int64(-1); d <= 1; d++ {
		if subtle.ConstantTimeCompare([]byte(totpCode(key, uint64(cur+d))), []byte(code)) == 1 {
			step = cur + d
		}
	}
	return step, step != 0
}

// 两步验证码的失败计数和防重放，按账号（user_id）记。本地登录、个人中心开关两步验证都算在同一个账号上：
//
//	同一个账号 totpFailWindow 里错满 totpFailMax 次，之后 totpLockLife 里这个账号的验证码一律不认（回 -10039），
//	不然知道口令的人几分钟就能把 6 位的码试出来；验证码对了清零。
//	一个账号用掉过的时间步记下来，同一步或更早的步的码不再认（算一次错）：看到过别人输的码也拿不去再用。
//
// 只记在进程内存里：重启就清零，多个进程各记各的。
const (
	totpFailMax      = 5                // 一个窗口里最多错这么多次
	totpFailWindow   = 10 * time.Minute // 窗口从这一轮第一次错的时候算
	totpLockLife     = 15 * time.Minute // 错满之后锁这么久，从错满的那一次算，锁着的时候再试不往后推
	totpGuardMax     = 10000            // 表里最多记这么多个账号，照 OIDC 票的那张表（sysauth 的 onceStore）的写法设上限
	totpSweepMinWait = time.Minute      // 全表过期清扫最小间隔，避免每次校验都在全局互斥锁内做 O(N) 扫描
)

var totpGuard = struct {
	mu        sync.Mutex
	m         map[string]totpGuardItem
	lastSweep time.Time
}{}

type totpGuardItem struct {
	fails    int       // 这一轮错了几次
	since    time.Time // 这一轮第一次错的时刻；零值是这一轮还没错过
	locked   time.Time // 锁到这个时刻；过了就是没锁
	lastStep int64     // 最近一次用掉的时间步；0 是没有
}

// idle 这一项已经不起作用、可以清掉了：这一轮的窗口过了、没锁着、用掉的时间步也已经在容差之外（不会再有码对上它或更早的步）
func (it totpGuardItem) idle(now time.Time) bool {
	return !now.Before(it.since.Add(totpFailWindow)) && !now.Before(it.locked) && now.Unix()/totpStep-1 > it.lastStep
}

// TotpCheck 验这个账号的两步验证码，通过返回 0。不通过返回 -10037（码不对，或者这一步的码已经用过），
// 或者 -10039（这个账号错得太多、锁着，码对也不认）。
// 通过的那一步当场记成用掉，和"验"在同一把锁里：同一个码不管是同时来的还是后来的，只认一次。
// 所以调用的地方要把验验证码放在最后一步：验过之后这次操作没成，再来得换下一个码（见 sysauth 的 Page_Login）。
// 表满了（同时有 totpGuardMax 个账号记着，正常用不到）时新来的账号也回 -10039：记不下来就不让试
func TotpCheck(userId, secret, code string) int {
	now := time.Now()
	plainSecret, err := DecryptTotpSecret(userId, secret)
	var (
		step int64
		ok   bool
	)
	if err != nil {
		log.Warnf("解密管理员 %s 的 TOTP 密钥失败: %v", userId, err)
	} else {
		step, ok = totpMatch(plainSecret, code, now)
	}
	totpGuard.mu.Lock()
	defer totpGuard.mu.Unlock()
	// 按最小间隔节流全表过期清理；达到容量上限时强制清理一次，避免热路径每次校验持全局锁 O(N) 扫描
	if len(totpGuard.m) > 0 && (now.Sub(totpGuard.lastSweep) >= totpSweepMinWait || len(totpGuard.m) >= totpGuardMax) {
		for k, it := range totpGuard.m {
			if it.idle(now) {
				delete(totpGuard.m, k)
			}
		}
		totpGuard.lastSweep = now
	}
	it, found := totpGuard.m[userId]
	if found && it.idle(now) {
		delete(totpGuard.m, userId)
		it, found = totpGuardItem{}, false
	}
	if !found && len(totpGuard.m) >= totpGuardMax {
		log.Warnf("两步验证的计数表满了（%d 个账号），%s 这次不让验", totpGuardMax, userId)
		return utils.Resp_code_loginFail10039
	}
	respCode := 0
	switch {
	case now.Before(it.locked):
		return utils.Resp_code_loginFail10039
	case ok && step > it.lastStep:
		it.fails, it.since, it.lastStep = 0, time.Time{}, step
	default:
		if !now.Before(it.since.Add(totpFailWindow)) {
			it.fails, it.since = 0, now // 上一轮的窗口过了（或者还没错过），从这一次重新算
		}
		it.fails++
		respCode = utils.Resp_code_loginFail10037
		if it.fails >= totpFailMax {
			it.locked = now.Add(totpLockLife)
			it.fails, it.since = 0, time.Time{} // 锁过之后重新算
			respCode = utils.Resp_code_loginFail10039
		}
	}
	if totpGuard.m == nil {
		totpGuard.m = map[string]totpGuardItem{}
	}
	totpGuard.m[userId] = it
	return respCode
}

// TotpReset 清除指定账号在进程内存中的两步验证失败计数、锁定状态与防重放时间步。
// 并发安全（受 totpGuard.mu 互斥锁保护）；供管理员在后台替他人重置两步验证提交成功后调用，
// 确保对方重新登录后可立即重新绑定新验证器，不会被重置前的锁定或同时间步记录阻断。
func TotpReset(userId string) {
	if userId == "" {
		return
	}
	totpGuard.mu.Lock()
	delete(totpGuard.m, userId)
	totpGuard.mu.Unlock()
}

// totpCode 第 counter 步的验证码（RFC 4226 的 HOTP：HMAC-SHA1 之后动态截取 31 位，取后 6 位十进制）
func totpCode(key []byte, counter uint64) string {
	mac := hmac.New(sha1.New, key)
	_ = binary.Write(mac, binary.BigEndian, counter) // 写进 hash 不会出错
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	v := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	return fmt.Sprintf("%06d", v%1000000)
}
