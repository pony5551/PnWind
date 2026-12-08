package sysauth

import (
	"strings"
	"sync"
	"time"
)

const (
	guardMaxEntries = 50000            // 单个维度桶的内存有界上限，防止随机账号/IP 洪泛引发 OOM
	ipFailWindow    = time.Minute      // 单 IP 统计窗口
	ipFailLimit     = 20               // 单 IP 1 分钟最多失败 20 次
	ipLockDuration  = 5 * time.Minute  // 单 IP 冷却时长
	userFailWindow  = 15 * time.Minute // 单 (IP, 账号) 统计窗口
	userFailLimit   = 5                // 单 (IP, 账号) 15 分钟连续失败 5 次触发锁定
	userLockDur     = 15 * time.Minute // 单 (IP, 账号) 锁定时长
)

type failBucket struct {
	count       int
	windowStart time.Time
	lockedUntil time.Time
	lastSeen    time.Time
}

// LoginGuard 基于独立双有界内存表的登录防爆破守卫（单 IP 维度 + (IP, 账号) 组合维度）。
// 设计要点：
//   - ipBuckets 与 pairBuckets 各自独立计数上限，杜绝洪泛其中一张表将另一张表的锁定条目挤出导致绕过；
//   - 账号锁定按 (IP, 账号) 组合键隔离，既阻断针对指定账号的暴力破解与别名轮换，又防止外网攻击者远程把 superadmin 全网锁死；
//   - 淘汰时优先清理过期条目与未锁定条目，避免活跃锁定记录被新请求覆盖。
//
// 并发安全：内部以单把 sync.Mutex 保护全部读写。
type LoginGuard struct {
	mu          sync.Mutex
	ipBuckets   map[string]*failBucket
	pairBuckets map[string]*failBucket
	maxPerMap   int
	nowFn       func() time.Time
}

// NewLoginGuard 创建登录防爆破守卫；maxEntries 指定单张桶表的最大条目数。
func NewLoginGuard(maxEntries int) *LoginGuard {
	if maxEntries <= 0 {
		maxEntries = guardMaxEntries
	}
	return &LoginGuard{
		ipBuckets:   make(map[string]*failBucket),
		pairBuckets: make(map[string]*failBucket),
		maxPerMap:   maxEntries,
		nowFn:       time.Now,
	}
}

var defaultLoginGuard = NewLoginGuard(guardMaxEntries)

func normKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}

func makePairKey(ipKey, acctKey string) string {
	return ipKey + "\x00" + acctKey
}

// Check 在校验口令前检查当前 IP 或 (IP, 账号) 是否正处于冷却/锁定期。
func (g *LoginGuard) Check(ip, account string) (locked bool, retryAfter time.Duration, reason string) {
	now := g.nowFn()
	ipKey := normKey(ip)
	acctKey := normKey(account)

	g.mu.Lock()
	defer g.mu.Unlock()

	if ipKey != "" {
		if b, ok := g.ipBuckets[ipKey]; ok {
			if now.Before(b.lockedUntil) {
				return true, b.lockedUntil.Sub(now), "ip"
			}
			if !b.lockedUntil.IsZero() && !now.Before(b.lockedUntil) && now.Sub(b.windowStart) >= ipFailWindow {
				delete(g.ipBuckets, ipKey)
			}
		}
	}
	if ipKey != "" && acctKey != "" {
		pk := makePairKey(ipKey, acctKey)
		if b, ok := g.pairBuckets[pk]; ok {
			if now.Before(b.lockedUntil) {
				return true, b.lockedUntil.Sub(now), "user"
			}
			if !b.lockedUntil.IsZero() && !now.Before(b.lockedUntil) && now.Sub(b.windowStart) >= userFailWindow {
				delete(g.pairBuckets, pk)
			}
		}
	}
	return false, 0, ""
}

// RecordFailure 记录一次登录认证失败：单 IP 计数加 1，并对去重后的各个账号标识（提交名及规范 user_id）同步记录 (IP, 账号) 失败次数。
func (g *LoginGuard) RecordFailure(ip string, accounts ...string) {
	now := g.nowFn()
	ipKey := normKey(ip)
	if ipKey == "" {
		return
	}

	g.mu.Lock()
	defer g.mu.Unlock()

	g.recordLocked(g.ipBuckets, ipKey, now, ipFailWindow, ipFailLimit, ipLockDuration)

	seen := make(map[string]struct{}, len(accounts))
	for _, raw := range accounts {
		acctKey := normKey(raw)
		if acctKey == "" {
			continue
		}
		if _, dup := seen[acctKey]; dup {
			continue
		}
		seen[acctKey] = struct{}{}
		g.recordLocked(g.pairBuckets, makePairKey(ipKey, acctKey), now, userFailWindow, userFailLimit, userLockDur)
	}
}

// ResetAccount 登录成功后清除该来源 IP 下对应账号（含提交登录名与规范 user_id）的连续失败计数。
// 单 IP 总窗口保持自动衰减，避免正常登录绕过 IP 洪泛防护。
func (g *LoginGuard) ResetAccount(ip string, accounts ...string) {
	ipKey := normKey(ip)
	if ipKey == "" {
		return
	}
	g.mu.Lock()
	for _, raw := range accounts {
		if acctKey := normKey(raw); acctKey != "" {
			delete(g.pairBuckets, makePairKey(ipKey, acctKey))
		}
	}
	g.mu.Unlock()
}

// Size 返回当前跟踪的 IP 桶与 (IP, 账号) 桶数量（用于监控与内存有界单测）。
func (g *LoginGuard) Size() (ipCount, pairCount int) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return len(g.ipBuckets), len(g.pairBuckets)
}

func (g *LoginGuard) recordLocked(m map[string]*failBucket, key string, now time.Time, window time.Duration, limit int, lockDur time.Duration) {
	b, ok := m[key]
	if !ok {
		if len(m) >= g.maxPerMap {
			pruneMapLocked(m, now, window)
		}
		if len(m) >= g.maxPerMap {
			evictOldestUnlockedFirst(m, now)
		}
		b = &failBucket{windowStart: now, lastSeen: now}
		m[key] = b
	}
	b.lastSeen = now
	// 窗口过期且未锁定，重置计数窗口
	if now.Sub(b.windowStart) >= window && !now.Before(b.lockedUntil) {
		b.count = 0
		b.windowStart = now
		b.lockedUntil = time.Time{}
	}
	b.count++
	if b.count >= limit {
		b.lockedUntil = now.Add(lockDur)
		b.count = 0
		b.windowStart = now
	}
}

func pruneMapLocked(m map[string]*failBucket, now time.Time, window time.Duration) {
	for k, b := range m {
		if !now.Before(b.lockedUntil) && now.Sub(b.lastSeen) >= window {
			delete(m, k)
		}
	}
}

// evictOldestUnlockedFirst 优先淘汰最久未活跃且未处于锁定态的条目，避免活跃锁定记录被洪泛挤出。
func evictOldestUnlockedFirst(m map[string]*failBucket, now time.Time) {
	var unlockedKey, anyKey string
	var unlockedTime, anyTime time.Time
	hasUnlocked, hasAny := false, false
	for k, b := range m {
		if !hasAny || b.lastSeen.Before(anyTime) {
			anyKey = k
			anyTime = b.lastSeen
			hasAny = true
		}
		if !now.Before(b.lockedUntil) {
			if !hasUnlocked || b.lastSeen.Before(unlockedTime) {
				unlockedKey = k
				unlockedTime = b.lastSeen
				hasUnlocked = true
			}
		}
	}
	if hasUnlocked {
		delete(m, unlockedKey)
	} else if hasAny {
		delete(m, anyKey)
	}
}
