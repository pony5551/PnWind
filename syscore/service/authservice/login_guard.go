package authservice

import (
	"net/netip"
	"sync"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"
)

// 用户登录的失败次数限制：同一账号连错 5 次锁 15 分钟，同一公网地址 10 分钟里错 30 次也拦
// （管理员登录由 admin_login_guard.go 独立管控）。照管理员两步验证的 totpGuard（totp.go）的做法，只记在进程内存里：
// 重启就清零，多个进程各记各的。
//
//	按账号（userAcctGuard）：键是登录时填的账号（手机号、邮箱或用户名称，转成小写）。库里有没有这个账号都记：
//	  只记有的，"试几次以后会不会被锁"就成了探一个账号存不存在的办法。口令对了清零。
//	  锁着的时候口令对也不让登：不然锁不住正在一个个试口令的人。
//	  一个用户的手机号、邮箱是两个键，各算各的。
//	按地址（userIPGuard）：键是请求的来源地址，只记公网地址（见 publicIP）。口令对了不清：
//	  一个地址拿一个口令挨个账号试，中间蒙对一个，不该让它从头再来。
//	  这张表满了的时候新来的地址记不下来、也就不拦（按账号的那一张照样管着）。
//	改密码（userPwdGuard）：个人中心改密码时核对原密码，键是用户编号，次数和按账号的一样：
//	  拿到一次登录状态的人不能拿它无限次地试原密码。单独一张表：登录那张的键是别人填的，不和它混在一起。
const (
	userAcctFailMax = 5                // 一个账号一轮里最多错这么多次
	userAcctWindow  = 15 * time.Minute // 一轮从第一次错的时候算，过了重新算
	userIPFailMax   = 30               // 一个地址一轮里最多错这么多次
	userIPWindow    = 10 * time.Minute
	userLockLife    = 15 * time.Minute // 错满之后锁这么久，从错满的那一次算；锁着的时候再试不往后推
	userGuardMax    = 100000           // 一张表里最多记这么多个键，照 totpGuard 的写法设上限
)

var (
	userAcctGuard = failGuard{max: userAcctFailMax, window: userAcctWindow, lock: userLockLife, limit: userGuardMax}
	userIPGuard   = failGuard{max: userIPFailMax, window: userIPWindow, lock: userLockLife, limit: userGuardMax}
	userPwdGuard  = failGuard{max: userAcctFailMax, window: userAcctWindow, lock: userLockLife, limit: userGuardMax}
)

// UserPwdTake 用户在个人中心改密码、核对原密码之前调：先记成一次失败（原密码对了再用 UserPwdReset 清掉）。
// 返回 false 是这个用户错得太多、正锁着，不让再试。个人中心的页面在 sysuser/，失败次数的表（userPwdGuard）在这里
func UserPwdTake(userID string) bool { return userPwdGuard.take(userID, time.Now()) }

// UserPwdReset 原密码核对通过了：清掉这个用户的失败次数
func UserPwdReset(userID string) { userPwdGuard.reset(userID) }

// failGuard 一张失败计数表：一个键 window 里错满 max 次，之后 lock 这么久里这个键一律不让试。
type failGuard struct {
	max    int
	window time.Duration
	lock   time.Duration
	limit  int

	mu     sync.Mutex
	m      map[string]failItem
	swept  time.Time // 上一次清过期项的时刻
	warned time.Time // 上一次因为表满了记日志的时刻
}

type failItem struct {
	fails  int       // 这一轮错了几次
	since  time.Time // 这一轮第一次错的时刻；零值是这一轮还没错过
	locked time.Time // 锁到这个时刻；过了就是没锁
}

// idle 这一项已经不起作用、可以清掉了：这一轮的窗口过了，也没锁着
func (g *failGuard) idle(it failItem, now time.Time) bool {
	return !now.Before(it.since.Add(g.window)) && !now.Before(it.locked)
}

// sweep 清掉已经不起作用的项。整张表扫一遍，所以隔 10 秒以上才做一次：表大的时候不能每个请求都扫。调用的地方拿着锁
func (g *failGuard) sweep(now time.Time) {
	if now.Sub(g.swept) < 10*time.Second {
		return
	}
	g.swept = now
	for k, it := range g.m {
		if g.idle(it, now) {
			delete(g.m, k)
		}
	}
}

// blocked 这个键现在是不是锁着。只看、不记。
func (g *failGuard) blocked(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return now.Before(g.m[key].locked)
}

// take 这个键要试一次：锁着返回 false；没锁就先记成一次失败、返回 true，试对了由调用的地方 reset 清掉。
// "看有没有锁"和"记一次"在同一把锁里：同一个键同时来再多请求，放过去的也不超过 max 个。
// 表满了（同时记着 limit 个键，正常用不到）而这个键不在表里时也返回 false：记不下来就不让试。
func (g *failGuard) take(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sweep(now)
	it, found := g.m[key]
	if now.Before(it.locked) {
		return false
	}
	if !found && len(g.m) >= g.limit {
		if now.Sub(g.warned) >= time.Minute { // 被人灌满的时候每个请求都会走到这里，日志一分钟只记一条
			g.warned = now
			log.Warnf("登录失败次数的计数表满了（%d 项），新来的暂时不让试", g.limit)
		}
		return false
	}
	if !now.Before(it.since.Add(g.window)) {
		it.fails, it.since = 0, now // 上一轮的窗口过了（或者还没错过），从这一次重新算
	}
	it.fails++
	if it.fails >= g.max {
		it.locked = now.Add(g.lock)
		it.fails, it.since = 0, time.Time{} // 锁过之后重新算
	}
	if g.m == nil {
		g.m = map[string]failItem{}
	}
	g.m[key] = it
	return true
}

// reset 清掉这个键的计数：试对了。
func (g *failGuard) reset(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.m, key)
}

// publicIP 这个来源地址是不是公网地址：按地址限制只对公网地址做。
// 平台前面有 http 反向代理、又没开 PROXY 协议时，平台看到的来源都是代理的地址（本机或者内网的），
// 按它算等于所有人共用一个计数，有人错满 30 次，所有人都登不了。认不出来的地址也不算。
func publicIP(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast()
}
