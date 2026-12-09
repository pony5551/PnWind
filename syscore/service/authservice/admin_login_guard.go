// 文件职责：管理员登录（本地口令/LDAP）防爆破限流与锁定守卫（独立双有界内存表：单 IP + (IP, 账号)）。
// 与普通用户登录限流（login_guard.go）相互独立、互不干扰。
// 并发安全：AdminLoginGuard 内部以单把 sync.Mutex 保护全部读写；
//   - 通过 TryAcquire/AcquireAlias 在口令/LDAP 校验前原子预占并发额度（count + inFlight），彻底消除并发 TOCTOU 爆破绕过；
//   - 每个桶表使用双侵入式双向链表（regularList + protectList）实现严格 O(1) 满表淘汰与增量过期清理，消除满表全扫描锁停顿；
//   - IP 键统一经 normalizeIPKey 将 IPv6 归并至 /64 网段，并在桶内记录每锁定周期审计与日志限频状态，防止被锁后高频发包写爆 db_sys_logopt。
package authservice

import (
	"slices"
	"strings"
	"sync"
	"time"
)

const (
	adminGuardMaxEntries   = 50000            // 单个维度桶的内存有界上限，防止随机账号/IP 洪泛引发 OOM
	adminIPFailWindow      = time.Minute      // 单 IP 统计窗口
	adminIPFailLimit       = 20               // 单 IP 1 分钟最多失败 20 次
	adminIPLockDuration    = 5 * time.Minute  // 单 IP 冷却时长
	adminUserFailWindow    = 15 * time.Minute // 单 (IP, 账号) 统计窗口
	adminUserFailLimit     = 5                // 单 (IP, 账号) 15 分钟连续失败 5 次触发锁定
	adminUserLockDur       = 15 * time.Minute // 单 (IP, 账号) 锁定时长
	adminReapSteps         = 8                // 满表时每次增量检查链表头部的最大步长（O(1)）
	adminBlockWarnInterval = 30 * time.Second // 同一锁定桶拦截文本日志的最小输出间隔
)

type adminFailBucket struct {
	key         string
	count       int       // 本窗口已确认失败次数
	inFlight    int       // 当前正在执行口令/LDAP 校验的在途并发数（防 TOCTOU 并发爆破）
	windowStart time.Time // 当前窗口开始时刻
	lockedUntil time.Time // 锁定截止时刻（零值表示未锁定）
	lastSeen    time.Time // 最近活跃时刻
	auditLogged bool      // 本锁定周期是否已写过 1 条 db_sys_logopt 审计日志（防写爆表）
	lastWarnAt  time.Time // 本锁定周期最近一次输出应用告警日志的时刻

	prev      *adminFailBucket
	next      *adminFailBucket
	inProtect bool // false=普通未锁且无在途链表（满表优先淘汰），true=锁定或在途保护链表
	linked    bool // 是否已挂入链表
}

// adminBucketTable 单维度有界失败桶表，内含哈希索引与双侵入式双向链表，所有操作均为 O(1)。
// 调用方必须持有外层 AdminLoginGuard.mu。
type adminBucketTable struct {
	entries     map[string]*adminFailBucket
	regularHead *adminFailBucket
	regularTail *adminFailBucket
	protectHead *adminFailBucket
	protectTail *adminFailBucket
	maxEntries  int
	window      time.Duration
	limit       int
	lockDur     time.Duration
}

func newAdminBucketTable(maxEntries int, window time.Duration, limit int, lockDur time.Duration) adminBucketTable {
	return adminBucketTable{
		entries:    make(map[string]*adminFailBucket),
		maxEntries: maxEntries,
		window:     window,
		limit:      limit,
		lockDur:    lockDur,
	}
}

func (tb *adminBucketTable) unlink(b *adminFailBucket) {
	if !b.linked {
		return
	}
	var head, tail **adminFailBucket
	if b.inProtect {
		head, tail = &tb.protectHead, &tb.protectTail
	} else {
		head, tail = &tb.regularHead, &tb.regularTail
	}
	if b.prev != nil {
		b.prev.next = b.next
	} else {
		*head = b.next
	}
	if b.next != nil {
		b.next.prev = b.prev
	} else {
		*tail = b.prev
	}
	b.prev, b.next = nil, nil
	b.linked = false
}

func (tb *adminBucketTable) pushTail(b *adminFailBucket, protect bool) {
	if b.linked {
		tb.unlink(b)
	}
	var head, tail **adminFailBucket
	if protect {
		head, tail = &tb.protectHead, &tb.protectTail
	} else {
		head, tail = &tb.regularHead, &tb.regularTail
	}
	b.inProtect = protect
	b.prev = *tail
	b.next = nil
	if *tail != nil {
		(*tail).next = b
	} else {
		*head = b
	}
	*tail = b
	b.linked = true
}

func (tb *adminBucketTable) remove(b *adminFailBucket) {
	tb.unlink(b)
	delete(tb.entries, b.key)
}

func (tb *adminBucketTable) isProtected(b *adminFailBucket, now time.Time) bool {
	return b.inFlight > 0 || now.Before(b.lockedUntil)
}

func (tb *adminBucketTable) isExpired(b *adminFailBucket, now time.Time) bool {
	return b.inFlight == 0 && !now.Before(b.lockedUntil) && now.Sub(b.lastSeen) >= tb.window
}

// reapHeads 按固定小步长清理两条链表头部已过期的条目，并在 protectHead 锁到期时顺手回收或降级。
func (tb *adminBucketTable) reapHeads(now time.Time, maxSteps int) {
	for steps := 0; steps < maxSteps && tb.regularHead != nil; steps++ {
		if !tb.isExpired(tb.regularHead, now) {
			break
		}
		tb.remove(tb.regularHead)
	}
	for steps := 0; steps < maxSteps && tb.protectHead != nil; steps++ {
		h := tb.protectHead
		if h.inFlight > 0 || now.Before(h.lockedUntil) {
			break
		}
		if h.count == 0 || now.Sub(h.lastSeen) >= tb.window {
			tb.remove(h)
		} else {
			tb.pushTail(h, false)
		}
	}
}

// evictOne 在满表时 O(1) 腾出 1 个槽位：先清头部过期项，再淘汰 regularHead（最久未活跃且未锁定/无在途），
// 仅当全表均为保护项时才从 protectHead 中淘汰最早且无在途请求的锁定项。
func (tb *adminBucketTable) evictOne(now time.Time) {
	tb.reapHeads(now, adminReapSteps)
	if len(tb.entries) < tb.maxEntries {
		return
	}
	if tb.regularHead != nil {
		tb.remove(tb.regularHead)
		return
	}
	for cur := tb.protectHead; cur != nil; cur = cur.next {
		if cur.inFlight == 0 {
			tb.remove(cur)
			return
		}
	}
}

// getOrCreate 获取或创建桶；新桶触发满表判断时走 O(1) 淘汰。
func (tb *adminBucketTable) getOrCreate(key string, now time.Time) *adminFailBucket {
	if b, ok := tb.entries[key]; ok {
		return b
	}
	if tb.maxEntries > 0 && len(tb.entries) >= tb.maxEntries {
		tb.evictOne(now)
	}
	b := &adminFailBucket{
		key:         key,
		windowStart: now,
		lastSeen:    now,
	}
	tb.entries[key] = b
	return b
}

// refreshWindow 若窗口已过且未锁定且无在途请求，则重置本轮窗口计数与周期审计标记。
func (tb *adminBucketTable) refreshWindow(b *adminFailBucket, now time.Time) {
	if b.inFlight == 0 && !now.Before(b.lockedUntil) {
		if !b.lockedUntil.IsZero() || now.Sub(b.windowStart) >= tb.window {
			b.count = 0
			b.windowStart = now
			b.lockedUntil = time.Time{}
			b.auditLogged = false
			b.lastWarnAt = time.Time{}
		}
	}
}

// checkBlocked 检查桶当前是否被锁定或已被在途并发请求占满全部可用额度；
// 若消费限频标记（consumeAudit=true），在锁内原子判定本次拦截是否需要写审计表与输出文本日志。
func (tb *adminBucketTable) checkBlocked(key string, now time.Time, reason string, consumeAudit bool) AdminLockStatus {
	b, ok := tb.entries[key]
	if !ok {
		return AdminLockStatus{}
	}
	// 1. 处于正式锁定期
	if now.Before(b.lockedUntil) {
		st := AdminLockStatus{
			Locked:     true,
			RetryAfter: b.lockedUntil.Sub(now),
			Reason:     reason,
		}
		if consumeAudit {
			st.ShouldAudit, st.ShouldLog = markBlockThrottle(b, now)
		}
		return st
	}
	// 2. 锁已到期或窗口已过期且无在途请求：顺手清理过期桶
	if b.inFlight == 0 && (!b.lockedUntil.IsZero() || now.Sub(b.windowStart) >= tb.window) {
		if now.Sub(b.windowStart) >= tb.window || b.count == 0 {
			tb.remove(b)
			return AdminLockStatus{}
		}
		b.lockedUntil = time.Time{}
		b.auditLogged = false
		b.lastWarnAt = time.Time{}
	}
	// 3. 在途并发 + 已确认失败已达上限（阻断 TOCTOU 并发穿透）
	if b.count+b.inFlight >= tb.limit {
		st := AdminLockStatus{
			Locked:     true,
			RetryAfter: tb.lockDur,
			Reason:     reason,
		}
		if consumeAudit {
			st.ShouldAudit, st.ShouldLog = markBlockThrottle(b, now)
		}
		return st
	}
	return AdminLockStatus{}
}

func markBlockThrottle(b *adminFailBucket, now time.Time) (shouldAudit, shouldLog bool) {
	if !b.auditLogged {
		b.auditLogged = true
		shouldAudit = true
	}
	if b.lastWarnAt.IsZero() || now.Sub(b.lastWarnAt) >= adminBlockWarnInterval {
		b.lastWarnAt = now
		shouldLog = true
	}
	return shouldAudit, shouldLog
}

// reserve 为通过预检的请求原子预占 1 个在途并发额度。
func (tb *adminBucketTable) reserve(key string, now time.Time) {
	b := tb.getOrCreate(key, now)
	tb.refreshWindow(b, now)
	b.inFlight++
	b.lastSeen = now
	tb.pushTail(b, true)
}

// release 在未计为口令失败时归还 1 个在途并发额度；若桶已空载则立即清理不占槽位。
func (tb *adminBucketTable) release(key string, now time.Time) {
	b, ok := tb.entries[key]
	if !ok {
		return
	}
	if b.inFlight > 0 {
		b.inFlight--
	}
	if b.inFlight == 0 && b.count == 0 && !now.Before(b.lockedUntil) {
		tb.remove(b)
		return
	}
	tb.pushTail(b, tb.isProtected(b, now))
}

// recordFailure 记录一次失败；fromInFlight 为 true 时先扣减 1 个在途额度再计入正式失败。
func (tb *adminBucketTable) recordFailure(key string, now time.Time, fromInFlight bool) {
	b := tb.getOrCreate(key, now)
	if fromInFlight && b.inFlight > 0 {
		b.inFlight--
	}
	b.lastSeen = now
	// 已经处于正式锁定期时保持锁定保护态，不重复覆盖锁定期限
	if now.Before(b.lockedUntil) {
		tb.pushTail(b, true)
		return
	}
	// 上一轮窗口已过且无其他在途请求时重置窗口
	if now.Sub(b.windowStart) >= tb.window && b.inFlight == 0 {
		b.count = 0
		b.windowStart = now
		b.lockedUntil = time.Time{}
		b.auditLogged = false
		b.lastWarnAt = time.Time{}
	}
	b.count++
	if b.count >= tb.limit {
		b.lockedUntil = now.Add(tb.lockDur)
		b.count = 0
		b.windowStart = now
		tb.pushTail(b, true)
		return
	}
	tb.pushTail(b, tb.isProtected(b, now))
}

// clearOnSuccess 登录成功后清空 (IP, 账号) 失败计数；若有其他并发在途请求仍持有该桶则保留桶结构并清零计数。
func (tb *adminBucketTable) clearOnSuccess(key string, fromInFlight bool) {
	b, ok := tb.entries[key]
	if !ok {
		return
	}
	if fromInFlight && b.inFlight > 0 {
		b.inFlight--
	}
	b.count = 0
	b.lockedUntil = time.Time{}
	b.auditLogged = false
	b.lastWarnAt = time.Time{}
	if b.inFlight == 0 {
		tb.remove(b)
		return
	}
	tb.pushTail(b, true)
}

// AdminLockStatus 描述一次限流检查或额度预占的拦截结果。
type AdminLockStatus struct {
	Locked      bool
	RetryAfter  time.Duration
	Reason      string
	ShouldAudit bool // 本锁定周期是否应落库 1 条 db_sys_logopt 审计记录（每锁定周期至多 true 一次）
	ShouldLog   bool // 本次拦截是否应输出限频后的应用文本警告日志
}

// AdminLoginTicket 表示一次管理员登录请求的原子并发额度预占凭证，用于消除 Check 与 RecordFailure 之间的 TOCTOU 窗口。
// 典型用法：调用 TryAcquire 后立即 `defer ticket.Release()`；
//   - 若 ticket.Locked 为真，直接拒绝；
//   - 若解析出规范 user_id 别名，调用 ticket.AcquireAlias(user.UserId) 追加原子预占；
//   - 若口令/LDAP 校验失败，调用 ticket.ConfirmFailure()；
//   - 若登录成功，调用 ticket.ReleaseSuccess()；
//   - 若中途因数据库故障、账号停用、待输入二次密码或 TOTP 提前返回，defer ticket.Release() 自动归还并发额度。
type AdminLoginTicket struct {
	AdminLockStatus

	guard    *AdminLoginGuard
	ipKey    string
	acctKeys []string
	settled  bool
}

// AcquireAlias 在根据提交登录名查出规范 user_id 后，原子检查并预占该别名对应的 (IP, 账号) 额度，
// 防止并发轮换 username / phone / email / user_id 绕过 5 次上限。
func (t *AdminLoginTicket) AcquireAlias(account string) AdminLockStatus {
	if t == nil || t.guard == nil || t.ipKey == "" {
		return AdminLockStatus{}
	}
	acctKey := adminNormKey(account)
	if acctKey == "" {
		return AdminLockStatus{}
	}
	g := t.guard
	now := g.nowFn()

	g.mu.Lock()
	defer g.mu.Unlock()
	if t.settled || slices.Contains(t.acctKeys, acctKey) {
		return AdminLockStatus{}
	}
	pk := makeAdminPairKey(t.ipKey, acctKey)
	if st := g.pairBuckets.checkBlocked(pk, now, "user", true); st.Locked {
		return st
	}
	g.pairBuckets.reserve(pk, now)
	t.acctKeys = append(t.acctKeys, acctKey)
	return AdminLockStatus{}
}

// ConfirmFailure 将本次预占的在途额度正式转为一次失败计数（同时计入单 IP 与所有已预占账号别名），达阈值自动锁定。
// 幂等：重复调用仅首次生效。
func (t *AdminLoginTicket) ConfirmFailure() {
	if t == nil || t.guard == nil || t.ipKey == "" {
		return
	}
	g := t.guard
	now := g.nowFn()

	g.mu.Lock()
	defer g.mu.Unlock()
	if t.settled {
		return
	}
	t.settled = true
	g.ipBuckets.recordFailure(t.ipKey, now, true)
	for _, acctKey := range t.acctKeys {
		g.pairBuckets.recordFailure(makeAdminPairKey(t.ipKey, acctKey), now, true)
	}
}

// ReleaseSuccess 登录成功后归还单 IP 在途额度（不抹除该 IP 此前对其他账号的失败记录），并清除所有已预占账号的失败计数。
// 幂等：重复调用仅首次生效。
func (t *AdminLoginTicket) ReleaseSuccess() {
	if t == nil || t.guard == nil || t.ipKey == "" {
		return
	}
	g := t.guard
	now := g.nowFn()

	g.mu.Lock()
	defer g.mu.Unlock()
	if t.settled {
		return
	}
	t.settled = true
	g.ipBuckets.release(t.ipKey, now)
	for _, acctKey := range t.acctKeys {
		g.pairBuckets.clearOnSuccess(makeAdminPairKey(t.ipKey, acctKey), true)
	}
}

// Release 归还尚未结算（既未 ConfirmFailure 也未 ReleaseSuccess）的在途并发额度，供 defer 兜底防泄漏。
func (t *AdminLoginTicket) Release() {
	if t == nil || t.guard == nil || t.ipKey == "" {
		return
	}
	g := t.guard
	now := g.nowFn()

	g.mu.Lock()
	defer g.mu.Unlock()
	if t.settled {
		return
	}
	t.settled = true
	g.ipBuckets.release(t.ipKey, now)
	for _, acctKey := range t.acctKeys {
		g.pairBuckets.release(makeAdminPairKey(t.ipKey, acctKey), now)
	}
}

// AdminLoginGuard 基于独立双有界内存表的管理员登录防爆破守卫（单 IP 维度 + (IP, 账号) 组合维度）。
// 设计要点：
//   - ipBuckets 与 pairBuckets 各自独立计数上限，杜绝洪泛其中一张表将另一张表的锁定条目挤出导致绕过；
//   - 账号锁定按 (IP, 账号) 组合键隔离，IPv6 自动归并至 /64 前缀，既阻断针对指定账号的暴力破解与别名轮换，又防止外网攻击者远程把 superadmin 全网锁死；
//   - 采用双侵入式链表 O(1) 淘汰，优先清理过期条目与未锁定条目，避免满表锁停顿与活跃锁定记录被覆盖。
type AdminLoginGuard struct {
	mu          sync.Mutex
	ipBuckets   adminBucketTable
	pairBuckets adminBucketTable
	maxPerMap   int
	nowFn       func() time.Time
}

// NewAdminLoginGuard 创建管理员登录防爆破守卫；maxEntries 指定单张桶表的最大条目数。
func NewAdminLoginGuard(maxEntries int) *AdminLoginGuard {
	if maxEntries <= 0 {
		maxEntries = adminGuardMaxEntries
	}
	return &AdminLoginGuard{
		ipBuckets:   newAdminBucketTable(maxEntries, adminIPFailWindow, adminIPFailLimit, adminIPLockDuration),
		pairBuckets: newAdminBucketTable(maxEntries, adminUserFailWindow, adminUserFailLimit, adminUserLockDur),
		maxPerMap:   maxEntries,
		nowFn:       time.Now,
	}
}

// DefaultAdminLoginGuard 进程级管理员登录防爆破默认守卫实例。
var DefaultAdminLoginGuard = NewAdminLoginGuard(adminGuardMaxEntries)

func adminNormKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func makeAdminPairKey(ipKey, acctKey string) string {
	return ipKey + "\x00" + acctKey
}

func dedupeAdminAccounts(accounts []string) []string {
	if len(accounts) == 0 {
		return nil
	}
	out := make([]string, 0, len(accounts))
	for _, raw := range accounts {
		acctKey := adminNormKey(raw)
		if acctKey == "" || slices.Contains(out, acctKey) {
			continue
		}
		out = append(out, acctKey)
	}
	return out
}

// TryAcquire 在口令或 LDAP 校验前原子检查锁定态并预占 1 次并发额度，彻底杜绝并发 TOCTOU 穿透失败阈值。
// 返回的 *AdminLoginTicket 永不为 nil，调用方可在获取后立即 `defer ticket.Release()`。
func (g *AdminLoginGuard) TryAcquire(ip string, accounts ...string) *AdminLoginTicket {
	ipKey := normalizeIPKey(ip)
	if ipKey == "" {
		return &AdminLoginTicket{settled: true}
	}
	acctKeys := dedupeAdminAccounts(accounts)
	now := g.nowFn()

	g.mu.Lock()
	defer g.mu.Unlock()

	// 顺手做极轻量 O(1) 头部过期清理
	g.ipBuckets.reapHeads(now, 2)
	g.pairBuckets.reapHeads(now, 2)

	if st := g.ipBuckets.checkBlocked(ipKey, now, "ip", true); st.Locked {
		return &AdminLoginTicket{AdminLockStatus: st, settled: true}
	}
	for _, acctKey := range acctKeys {
		if st := g.pairBuckets.checkBlocked(makeAdminPairKey(ipKey, acctKey), now, "user", true); st.Locked {
			return &AdminLoginTicket{AdminLockStatus: st, settled: true}
		}
	}

	g.ipBuckets.reserve(ipKey, now)
	for _, acctKey := range acctKeys {
		g.pairBuckets.reserve(makeAdminPairKey(ipKey, acctKey), now)
	}
	return &AdminLoginTicket{
		guard:    g,
		ipKey:    ipKey,
		acctKeys: acctKeys,
	}
}

// Check 在校验口令前只读检查当前 IP 或 (IP, 账号) 是否正处于冷却/锁定期（或在途并发已占满上限）。
func (g *AdminLoginGuard) Check(ip, account string) (locked bool, retryAfter time.Duration, reason string) {
	now := g.nowFn()
	ipKey := normalizeIPKey(ip)
	acctKey := adminNormKey(account)

	g.mu.Lock()
	defer g.mu.Unlock()

	if ipKey != "" {
		if st := g.ipBuckets.checkBlocked(ipKey, now, "ip", false); st.Locked {
			return true, st.RetryAfter, st.Reason
		}
	}
	if ipKey != "" && acctKey != "" {
		if st := g.pairBuckets.checkBlocked(makeAdminPairKey(ipKey, acctKey), now, "user", false); st.Locked {
			return true, st.RetryAfter, st.Reason
		}
	}
	return false, 0, ""
}

// RecordFailure 记录一次管理员登录认证失败：单 IP 计数加 1，并对去重后的各个账号标识（提交名及规范 user_id）同步记录 (IP, 账号) 失败次数。
func (g *AdminLoginGuard) RecordFailure(ip string, accounts ...string) {
	now := g.nowFn()
	ipKey := normalizeIPKey(ip)
	if ipKey == "" {
		return
	}
	acctKeys := dedupeAdminAccounts(accounts)

	g.mu.Lock()
	defer g.mu.Unlock()

	g.ipBuckets.recordFailure(ipKey, now, false)
	for _, acctKey := range acctKeys {
		g.pairBuckets.recordFailure(makeAdminPairKey(ipKey, acctKey), now, false)
	}
}

// ResetAccount 登录成功后清除该来源 IP 下对应账号（含提交登录名与规范 user_id）的连续失败计数。
// 单 IP 总窗口保持自动衰减，避免正常登录绕过 IP 洪泛防护。
func (g *AdminLoginGuard) ResetAccount(ip string, accounts ...string) {
	ipKey := normalizeIPKey(ip)
	if ipKey == "" {
		return
	}
	acctKeys := dedupeAdminAccounts(accounts)
	if len(acctKeys) == 0 {
		return
	}
	g.mu.Lock()
	for _, acctKey := range acctKeys {
		g.pairBuckets.clearOnSuccess(makeAdminPairKey(ipKey, acctKey), false)
	}
	g.mu.Unlock()
}

// Size 返回当前跟踪的 IP 桶与 (IP, 账号) 桶数量（用于监控与内存有界单测）。
func (g *AdminLoginGuard) Size() (ipCount, pairCount int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.ipBuckets.entries), len(g.pairBuckets.entries)
}
