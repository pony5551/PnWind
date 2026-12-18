// 文件职责：普通用户登录（账号/公网 IP）与普通用户/管理员个人中心改密失败次数限制器。
// 并发安全：每个 failGuard 实例内部由 sync.Mutex 保护全部读写；采用双侵入式双向链表（未锁定链表 + 锁定保护链表）
// 实现严格 O(1) 满表淘汰与增量过期清理，杜绝随机不存在账号洪泛导致合法用户全站锁死（DoS）或持锁全表扫描停顿。
package authservice

import (
	"net/netip"
	"strings"
	"sync"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"
)

// 用户登录的失败次数限制：同一账号连错 5 次锁 15 分钟，同一公网地址（IPv6 归并到 /64 前缀）10 分钟里错 30 次也拦
// （管理员登录由 admin_login_guard.go 独立管控）。照管理员两步验证的 totpGuard（totp.go）的做法，只记在进程内存里：
// 重启就清零，多个进程各记各的。
//
//	按账号（userAcctGuard）：键是登录时填的账号（手机号、邮箱或用户名称，转成小写）。库里有没有这个账号都记：
//	  只记有的，"试几次以后会不会被锁"就成了探一个账号存不存在的办法。口令对了清零。
//	  锁着的时候口令对也不让登：不然锁不住正在一个个试口令的人。
//	  一个用户的手机号、邮箱是两个键，各算各的。
//	按地址（userIPGuard）：键是归一化后的来源地址（只记公网地址，见 publicIP；IPv6 归并到 /64，见 normalizeIPKey）。口令对了不清：
//	  一个地址拿一个口令挨个账号试，中间蒙对一个，不该让它从头再来。
//	改密码（userPwdGuard）：个人中心改密码时核对原密码，键是用户编号，次数和按账号的一样：
//	  拿到一次登录状态的人不能拿它无限次地试原密码。单独一张表：登录那张的键是别人填的，不和它混在一起。
const (
	userAcctFailMax = 5                // 一个账号一轮里最多错这么多次
	userAcctWindow  = 15 * time.Minute // 一轮从第一次错的时候算，过了重新算
	userIPFailMax   = 30               // 一个地址（IPv6 按 /64）一轮里最多错这么多次
	userIPWindow    = 10 * time.Minute
	userLockLife    = 15 * time.Minute // 错满之后锁这么久，从错满的那一次算；锁着的时候再试不往后推
	userGuardMax    = 100000           // 一张表里最多记这么多个键，满表时按 O(1) 优先淘汰过期/未锁定最老条目

	failGuardReapSteps = 8 // 满表时每次增量探查链表头部过期条目的上限，保持 O(1) 锁持有时间
)

var (
	userAcctGuard = failGuard{max: userAcctFailMax, window: userAcctWindow, lock: userLockLife, limit: userGuardMax}
	userIPGuard   = failGuard{max: userIPFailMax, window: userIPWindow, lock: userLockLife, limit: userGuardMax}
	userPwdGuard  = failGuard{max: userAcctFailMax, window: userAcctWindow, lock: userLockLife, limit: userGuardMax}
	adminPwdGuard = failGuard{max: userAcctFailMax, window: userAcctWindow, lock: userLockLife, limit: userGuardMax}
)

// AccountGuard 面向通用底座与业务扩展模块的可复用有界防爆破限流器。
// 内部复用 failGuard 的 O(1) 双链表淘汰机制（优先保护已锁定目标，防随机键洪泛 DoS），
// 供上层业务为敏感校验（如二次口令、业务密码、验证码核验等）独立建表，不与内置通道互相干扰。
type AccountGuard struct {
	g failGuard
}

// NewAccountGuard 创建一个独立的账号/键级防爆破限流器。
// 参数非正数时自动回落至安全默认值（5 次 / 15 分钟窗口 / 15 分钟锁定 / 100,000 上限）。
func NewAccountGuard(maxFail int, window, lock time.Duration, limit int) *AccountGuard {
	if maxFail <= 0 {
		maxFail = userAcctFailMax
	}
	if window <= 0 {
		window = userAcctWindow
	}
	if lock <= 0 {
		lock = userLockLife
	}
	if limit <= 0 {
		limit = userGuardMax
	}
	return &AccountGuard{
		g: failGuard{max: maxFail, window: window, lock: lock, limit: limit},
	}
}

// Take 预占一次试错额度；若该 key 正处于锁定态则返回 false（应在慢哈希校验前调用，杜绝并发 TOCTOU 穿透）。
func (a *AccountGuard) Take(key string) bool { return a.g.take(key, time.Now()) }

// Reset 校验通过后清零该 key 的失败计数。
func (a *AccountGuard) Reset(key string) { a.g.reset(key) }

// Blocked 只读查询该 key 当前是否正处于锁定态。
func (a *AccountGuard) Blocked(key string) bool { return a.g.blocked(key, time.Now()) }

// UserPwdTake 用户在个人中心改密码、核对原密码之前调：先记成一次失败（原密码对了再用 UserPwdReset 清掉）。
// 返回 false 是这个用户错得太多、正锁着，不让再试。个人中心的页面在 sysuser/，失败次数的表（userPwdGuard）在这里
func UserPwdTake(userID string) bool { return userPwdGuard.take(userID, time.Now()) }

// UserPwdReset 原密码核对通过了：清掉这个用户的失败次数
func UserPwdReset(userID string) { userPwdGuard.reset(userID) }

// AdminPwdTake 管理员在个人中心修改密码、核对原密码前调用：先记一次失败（原密码核对通过后由 AdminPwdReset 清零）。
// 同一管理员 15 分钟内连错 5 次锁定 15 分钟，返回 false 表示正处于锁定态；在 bcrypt 校验前预占失败次数，消除并发 TOCTOU 穿透。
// 与普通用户的 userPwdGuard 独立分表，避免跨通道 user_id 碰撞。
func AdminPwdTake(userID string) bool { return adminPwdGuard.take(userID, time.Now()) }

// AdminPwdReset 原密码核对通过后清零该管理员的改密失败计数。
func AdminPwdReset(userID string) { adminPwdGuard.reset(userID) }

// failGuard 一张有界失败计数表：一个键 window 里错满 max 次，之后 lock 这么久里这个键一律不让试。
// 内部通过两条侵入式双向链表维护插入/活跃顺序：
//   - unlockedHead/unlockedTail：尚未触发锁定的活跃键（头部为最久未活跃项，满表时最先淘汰）；
//   - lockedHead/lockedTail：处于锁定保护态的键（头部为最早到期项，防止正常未锁洪泛把已锁攻击目标挤出）。
type failGuard struct {
	max    int
	window time.Duration
	lock   time.Duration
	limit  int

	mu           sync.Mutex
	m            map[string]*failItem
	unlockedHead *failItem
	unlockedTail *failItem
	lockedHead   *failItem
	lockedTail   *failItem
	warned       time.Time // 上一次因为表满触发淘汰记日志的时刻
}

type failItem struct {
	key      string
	fails    int       // 这一轮错了几次
	since    time.Time // 这一轮第一次错的时刻；零值是这一轮还没错过
	locked   time.Time // 锁到这个时刻；过了就是没锁
	lastSeen time.Time // 最近一次记录失败的时刻

	prev     *failItem
	next     *failItem
	inLocked bool // 当前所在链表：false=未锁定链表，true=锁定保护链表
	linked   bool // 是否已挂入任一条链表
}

// idle 这一项已经不起作用、可以清掉了：这一轮的窗口过了，也没锁着。调用方须持有 g.mu。
func (g *failGuard) idle(it *failItem, now time.Time) bool {
	return !now.Before(it.since.Add(g.window)) && !now.Before(it.locked)
}

// unlinkLocked 将条目从当前所在双向链表摘除。调用方须持有 g.mu。
func (g *failGuard) unlinkLocked(it *failItem) {
	if !it.linked {
		return
	}
	var head, tail **failItem
	if it.inLocked {
		head, tail = &g.lockedHead, &g.lockedTail
	} else {
		head, tail = &g.unlockedHead, &g.unlockedTail
	}
	if it.prev != nil {
		it.prev.next = it.next
	} else {
		*head = it.next
	}
	if it.next != nil {
		it.next.prev = it.prev
	} else {
		*tail = it.prev
	}
	it.prev, it.next = nil, nil
	it.linked = false
}

// pushTailLocked 将条目挂到指定链表尾部（最新位置）。若原本已在链表中则先摘除。调用方须持有 g.mu。
func (g *failGuard) pushTailLocked(it *failItem, locked bool) {
	if it.linked {
		g.unlinkLocked(it)
	}
	var head, tail **failItem
	if locked {
		head, tail = &g.lockedHead, &g.lockedTail
	} else {
		head, tail = &g.unlockedHead, &g.unlockedTail
	}
	it.inLocked = locked
	it.prev = *tail
	it.next = nil
	if *tail != nil {
		(*tail).next = it
	} else {
		*head = it
	}
	*tail = it
	it.linked = true
}

// deleteEntryLocked 从链表与哈希表中同步移除条目。调用方须持有 g.mu。
func (g *failGuard) deleteEntryLocked(it *failItem) {
	g.unlinkLocked(it)
	delete(g.m, it.key)
}

// reapExpiredHeadsLocked 按 O(1) 步长从两条链表头部清理已过期失效的条目，避免满表或常态下持锁全表 O(N) 扫描。
// 调用方须持有 g.mu。
func (g *failGuard) reapExpiredHeadsLocked(now time.Time, maxSteps int) {
	for steps := 0; steps < maxSteps && g.unlockedHead != nil; steps++ {
		if !g.idle(g.unlockedHead, now) {
			break
		}
		g.deleteEntryLocked(g.unlockedHead)
	}
	for steps := 0; steps < maxSteps && g.lockedHead != nil; steps++ {
		if !g.idle(g.lockedHead, now) {
			break
		}
		g.deleteEntryLocked(g.lockedHead)
	}
}

// evictOneLocked 在表达到 limit 容量上限时腾出至少 1 个空位：
//  1. 优先从两条链表头部增量清理已过期的 idle 条目；
//  2. 若仍满，优先淘汰未锁定链表头部（最老且未处于锁定态的条目），保护已锁定的攻击目标不被随机账号洪泛挤出；
//  3. 仅当全表均处于锁定态的极端场景下，淘汰锁定链表头部（最早到期的条目），绝不采取全局 fail-closed 锁死新合法用户。
//
// 调用方须持有 g.mu。
func (g *failGuard) evictOneLocked(now time.Time) {
	g.reapExpiredHeadsLocked(now, failGuardReapSteps)
	if len(g.m) < g.limit {
		return
	}
	if g.unlockedHead != nil {
		g.deleteEntryLocked(g.unlockedHead)
	} else if g.lockedHead != nil {
		g.deleteEntryLocked(g.lockedHead)
	}
	if now.Sub(g.warned) >= time.Minute {
		g.warned = now
		log.Warnf("登录失败次数的计数表达到容量上限（%d 项），已按优先保护锁定项策略淘汰最老条目", g.limit)
	}
}

// blocked 这个键现在是不是锁着。只看、不记；若发现已完全过期则顺手清理。
func (g *failGuard) blocked(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	it, ok := g.m[key]
	if !ok {
		return false
	}
	if now.Before(it.locked) {
		return true
	}
	if g.idle(it, now) {
		g.deleteEntryLocked(it)
	}
	return false
}

// take 这个键要试一次：锁着返回 false；没锁就先记成一次失败、返回 true，试对了由调用的地方 reset 清掉。
// "看有没有锁"和"记一次"在同一把锁里：同一个键同时来再多请求，放过去的也不超过 max 个。
// 表达到 limit 容量上限时走有界 O(1) 淘汰（优先清过期项、再淘汰最老未锁定项），确保正常合法账号绝不因随机账号洪泛被全站锁死。
func (g *failGuard) take(key string, now time.Time) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	// 每次少量探查头部过期项（O(1)），无高昂全表扫描
	g.reapExpiredHeadsLocked(now, 2)

	it, found := g.m[key]
	if found {
		if now.Before(it.locked) {
			return false
		}
		if !now.Before(it.since.Add(g.window)) {
			it.fails, it.since, it.locked = 0, now, time.Time{} // 上一轮的窗口过了（或者锁定刚到期），从这一次重新算
		}
	} else {
		if g.limit > 0 && len(g.m) >= g.limit {
			g.evictOneLocked(now)
		}
		if g.m == nil {
			g.m = map[string]*failItem{}
		}
		it = &failItem{key: key, since: now}
		g.m[key] = it
	}
	it.fails++
	it.lastSeen = now
	if it.fails >= g.max {
		it.locked = now.Add(g.lock)
		it.fails, it.since = 0, time.Time{} // 锁过之后重新算
		g.pushTailLocked(it, true)
	} else {
		g.pushTailLocked(it, false)
	}
	return true
}

// reset 清掉这个键的计数：试对了。
func (g *failGuard) reset(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if it, ok := g.m[key]; ok {
		g.deleteEntryLocked(it)
	}
}

// normalizeIPKey 将来源地址归一化为限流桶键：
//   - 先去空白并解析 IP，IPv4 映射的 IPv6（::ffff:a.b.c.d）先 Unmap 为 IPv4；
//   - IPv4 保留单址；
//   - IPv6 统一归并至 /64 网段前缀（如 2001:db8:abcd:1::/64），杜绝同一公网 /64 子网轮换后缀绕过按 IP 限流；
//   - 无法解析为标准 IP 的非空串回退为小写去空白原串，保持兼容。
func normalizeIPKey(ip string) string {
	trimmed := strings.TrimSpace(ip)
	if trimmed == "" {
		return ""
	}
	addr, err := netip.ParseAddr(trimmed)
	if err != nil {
		return strings.ToLower(trimmed)
	}
	addr = addr.Unmap().WithZone("")
	if addr.Is6() {
		return netip.PrefixFrom(addr, 64).Masked().String()
	}
	return addr.String()
}

// publicIP 这个来源地址是不是公网地址：按地址限制只对公网地址做。
// 平台前面有 http 反向代理、又没开 PROXY 协议时，平台看到的来源都是代理的地址（本机或者内网的），
// 按它算等于所有人共用一个计数，有人错满 30 次，所有人都登不了。认不出来的地址也不算。
func publicIP(ip string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil {
		return false
	}
	addr = addr.Unmap()
	return addr.IsGlobalUnicast() && !addr.IsPrivate() && !addr.IsLoopback() && !addr.IsLinkLocalUnicast()
}
