// 文件职责：验证用户登录失败次数限制器（failGuard）的窗口计数、锁定与解锁、
// 容量上限淘汰、并发原子扣减及公网来源地址判定（publicIP）。

package authservice

import (
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// 失败计数表：错满就锁、锁到期放开、试对了清零、窗口过了重新算。
func TestFailGuard(t *testing.T) {
	g := failGuard{max: 3, window: time.Minute, lock: 10 * time.Minute, limit: 100}
	now := time.Unix(1_800_000_000, 0)

	for i := 1; i <= 3; i++ {
		if !g.take("a", now) {
			t.Fatalf("第 %d 次就不让试了，应当放过 3 次", i)
		}
	}
	if g.take("a", now) || !g.blocked("a", now) {
		t.Fatal("错满 3 次以后应当锁着")
	}
	if g.blocked("b", now) || !g.take("b", now) {
		t.Fatal("别的键不该受影响")
	}

	// 锁着的时候再试，锁的到期时间不往后推
	if g.take("a", now.Add(9*time.Minute)) {
		t.Fatal("锁没到期，不该放行")
	}
	unlocked := now.Add(10 * time.Minute)
	if g.blocked("a", unlocked) || !g.take("a", unlocked) {
		t.Fatal("锁到期以后应当放行")
	}

	// 试对了清零：之后又可以试满 3 次
	g.reset("a")
	for i := 1; i <= 3; i++ {
		if !g.take("a", unlocked) {
			t.Fatalf("清零以后第 %d 次就不让试了", i)
		}
	}
	if g.take("a", unlocked) {
		t.Fatal("清零以后再错满 3 次，应当又锁上")
	}

	// 窗口过了重新算：两次错隔了一个窗口，不累计
	g2 := failGuard{max: 3, window: time.Minute, lock: 10 * time.Minute, limit: 100}
	g2.take("c", now)
	g2.take("c", now)
	next := now.Add(time.Minute)
	first := g2.take("c", next)
	second := g2.take("c", next)
	if !first || !second {
		t.Fatal("上一轮的窗口过了，应当从头算")
	}
	if g2.blocked("c", next) {
		t.Fatal("新的一轮只错了 2 次，不该锁")
	}
}

// 表满了：优先清理过期项，再优先淘汰最老且未处于锁定态的条目，绝不因随机账号洪泛导致全新合法账号被全站锁死。
func TestFailGuardFull(t *testing.T) {
	g := failGuard{max: 3, window: time.Minute, lock: 10 * time.Minute, limit: 2}
	now := time.Unix(1_800_000_000, 0)

	// 让 "a" 触发锁定（3 次失败），让 "b" 处于未锁定态（1 次失败）
	for range 3 {
		if !g.take("a", now) {
			t.Fatal("a 未满 3 次应放行")
		}
	}
	if !g.blocked("a", now) {
		t.Fatal("a 错满 3 次后应处于锁定态")
	}
	if !g.take("b", now.Add(time.Second)) {
		t.Fatal("b 首次尝试应放行")
	}

	// 表已满（2/2）：新来的合法键 "c" 必须放行，且应淘汰未锁定的 "b"、保护已锁定的 "a"
	if !g.take("c", now.Add(2*time.Second)) {
		t.Fatal("表满时新合法键 c 必须放行，不得全站锁死")
	}
	if !g.blocked("a", now.Add(2*time.Second)) {
		t.Fatal("已锁定的攻击目标 a 不应被未锁定项挤出")
	}
	if len(g.m) > 2 {
		t.Fatalf("表大小超出上限 2: %d", len(g.m))
	}

	// 极端全锁场景（a、c 均被锁满）：新合法键 "d" 仍须放行（淘汰最早锁定的项），保证合法用户不被全站锁死
	g.take("c", now.Add(3*time.Second))
	g.take("c", now.Add(4*time.Second))
	if !g.blocked("c", now.Add(4*time.Second)) {
		t.Fatal("c 错满 3 次后应处于锁定态")
	}
	if !g.take("d", now.Add(5*time.Second)) {
		t.Fatal("全锁极端场景下新合法键 d 仍应放行")
	}
	if len(g.m) > 2 {
		t.Fatalf("表大小超出上限 2: %d", len(g.m))
	}
}

// TestFailGuardNoGlobalDoSAt100k 验证 REQ-01 验收条件：
// 灌入 100,000 个随机不存在账号各失败 1 次后，全新合法账号必须正常放行，且既有已锁定攻击目标仍受保护。
func TestFailGuardNoGlobalDoSAt100k(t *testing.T) {
	g := failGuard{max: userAcctFailMax, window: userAcctWindow, lock: userLockLife, limit: userGuardMax}
	now := time.Unix(1_800_000_000, 0)

	// 先锁定一个被爆破的账号
	for range userAcctFailMax {
		g.take("victim@example.com", now)
	}
	if !g.blocked("victim@example.com", now) {
		t.Fatal("victim 错满后应当锁定")
	}

	// 攻击者用 100,000 个随机不存在账号各错 1 次灌满表
	for i := range userGuardMax {
		g.take("nonexistent-"+strconv.Itoa(i), now.Add(time.Second))
	}
	if len(g.m) != userGuardMax {
		t.Fatalf("表内条目数应维持在上限 %d，实际 %d", userGuardMax, len(g.m))
	}

	// 全新合法账号必须放行（绝不全站锁死）
	if !g.take("legit-user@example.com", now.Add(2*time.Second)) {
		t.Fatal("灌满 100,000 个随机账号后，全新合法账号被错误拒登（全局 DoS 未修复）")
	}
	// 已锁定的 victim 仍保持锁定（未锁定的随机洪泛条目被优先淘汰）
	if !g.blocked("victim@example.com", now.Add(2*time.Second)) {
		t.Fatal("已锁定的 victim 不应被随机未锁定账号洪泛挤出")
	}
}

// TestNormalizeIPKeyAndIPv6Slash64 验证 REQ-01 验收条件：
// IPv6 统一归一化为 /64 前缀，同 /64 子网轮换后缀累计满 userIPFailMax 次后，新后缀地址必须被拦；不同 /64 不受影响。
func TestNormalizeIPKeyAndIPv6Slash64(t *testing.T) {
	if got := normalizeIPKey("2001:db8:abcd:1::1"); got != "2001:db8:abcd:1::/64" {
		t.Fatalf("IPv6 归并结果错误: %q", got)
	}
	if got := normalizeIPKey("2001:db8:abcd:1::ffff:9999"); got != "2001:db8:abcd:1::/64" {
		t.Fatalf("同 /64 不同后缀应归并到同一键，实际: %q", got)
	}
	if got := normalizeIPKey("::ffff:8.8.8.8"); got != "8.8.8.8" {
		t.Fatalf("IPv4 映射地址应 Unmap 为 IPv4，实际: %q", got)
	}
	if got := normalizeIPKey("8.8.8.8"); got != "8.8.8.8" {
		t.Fatalf("IPv4 单址不应被改写，实际: %q", got)
	}

	g := failGuard{max: userIPFailMax, window: userIPWindow, lock: userLockLife, limit: userGuardMax}
	now := time.Unix(1_800_000_000, 0)
	for i := 1; i <= userIPFailMax; i++ {
		ip := "2001:db8:abcd:1::" + strconv.FormatInt(int64(i), 16)
		if !publicIP(ip) {
			t.Fatalf("测试 IPv6 %s 应识别为公网地址", ip)
		}
		if !g.take(normalizeIPKey(ip), now) {
			t.Fatalf("第 %d 次失败不应提前被拦", i)
		}
	}
	// 同 /64 内的新后缀必须立即被拦
	for i := userIPFailMax + 1; i <= 64; i++ {
		ip := "2001:db8:abcd:1::" + strconv.FormatInt(int64(i), 16)
		if !g.blocked(normalizeIPKey(ip), now) {
			t.Fatalf("同 /64 子网新后缀 %s 应当被拦截", ip)
		}
	}
	// 不同 /64 子网不受影响
	if g.blocked(normalizeIPKey("2001:db8:abcd:2::1"), now) {
		t.Fatal("不同 /64 子网不应受影响")
	}
}

// 同一个键同时来很多请求：放过去的正好是 max 个。
func TestFailGuardConcurrent(t *testing.T) {
	g := failGuard{max: 5, window: time.Minute, lock: 10 * time.Minute, limit: 100}
	now := time.Unix(1_800_000_000, 0)
	var passed atomic.Int32
	var wg sync.WaitGroup
	for range 200 {
		wg.Go(func() {
			if g.take("a", now) {
				passed.Add(1)
			}
		})
	}
	wg.Wait()
	if n := passed.Load(); n != 5 {
		t.Fatalf("放过去 %d 个，应当正好 5 个", n)
	}
}

// 很多不同的键：表里记的不超过上限。
func TestFailGuardLimit(t *testing.T) {
	g := failGuard{max: 5, window: time.Minute, lock: 10 * time.Minute, limit: 50}
	now := time.Unix(1_800_000_000, 0)
	for i := range 500 {
		g.take("k"+strconv.Itoa(i), now)
	}
	if len(g.m) != 50 {
		t.Fatalf("表里记了 %d 项，上限是 50", len(g.m))
	}
}

// TestPublicIP 验证来源 IP 公网判定：公网 IPv4/IPv6 与 IPv4 映射的 IPv6 计入限流，
// 回环、私网、链路本地、未指定及非法地址一律跳过按 IP 限流。
func TestPublicIP(t *testing.T) {
	for ip, want := range map[string]bool{
		"8.8.8.8":              true,
		"2001:4860:4860::8888": true,
		"::ffff:8.8.8.8":       true, // IPv4 映射成的 IPv6 按 IPv4 看
		"127.0.0.1":            false,
		"::1":                  false,
		"10.1.2.3":             false,
		"172.16.0.1":           false,
		"192.168.1.1":          false,
		"::ffff:192.168.1.1":   false,
		"169.254.1.1":          false,
		"fe80::1":              false,
		"fd00::1":              false,
		"0.0.0.0":              false,
		"":                     false,
		"not-an-ip":            false,
	} {
		if got := publicIP(ip); got != want {
			t.Errorf("publicIP(%q) = %v，应当是 %v", ip, got, want)
		}
	}
}

// TestAdminPwdGuard 验证管理员个人中心改密限流守卫：
//   - 连续错满 5 次后锁定 15 分钟（第 6 次及锁定期内均拒绝，到期放行）；
//   - 原密码核对通过后调用 AdminPwdReset 清零计数；
//   - 与普通用户改密守卫 UserPwdTake/UserPwdReset 使用相同 userID 时完全独立互不干扰。
func TestAdminPwdGuard(t *testing.T) {
	const sharedID = "test-shared-pwd-guard-uid"
	const clockID = "test-admin-pwd-clock-uid"
	t.Cleanup(func() {
		AdminPwdReset(sharedID)
		AdminPwdReset(clockID)
		UserPwdReset(sharedID)
	})

	// 1. 通过公开 API 验证连错 5 次锁定、清零复位及与 UserPwdTake 隔离
	for i := 1; i <= userAcctFailMax; i++ {
		if !AdminPwdTake(sharedID) {
			t.Fatalf("管理员第 %d 次改密尝试不应提前被锁", i)
		}
	}
	if AdminPwdTake(sharedID) {
		t.Fatal("管理员连续错满 5 次后第 6 次应返回 false 锁定")
	}

	// 普通用户同 userID 通道不受管理员锁定影响
	if !UserPwdTake(sharedID) {
		t.Fatal("管理员改密锁定不应影响普通用户同 userID 的 UserPwdTake")
	}
	UserPwdReset(sharedID)

	// 反向隔离：普通用户连错 5 次锁定，管理员先清零后不受其影响
	AdminPwdReset(sharedID)
	for i := 1; i <= userAcctFailMax; i++ {
		if !UserPwdTake(sharedID) {
			t.Fatalf("普通用户第 %d 次改密尝试不应提前被锁", i)
		}
	}
	if UserPwdTake(sharedID) {
		t.Fatal("普通用户连续错满 5 次后第 6 次应返回 false 锁定")
	}
	if !AdminPwdTake(sharedID) {
		t.Fatal("普通用户改密锁定不应影响管理员同 userID 的 AdminPwdTake")
	}

	// 验证 AdminPwdReset 清零后可重新获得完整 5 次额度
	AdminPwdReset(sharedID)
	for i := 1; i <= userAcctFailMax; i++ {
		if !AdminPwdTake(sharedID) {
			t.Fatalf("AdminPwdReset 清零后第 %d 次尝试应放行", i)
		}
	}
	if AdminPwdTake(sharedID) {
		t.Fatal("AdminPwdReset 清零后再错满 5 次应重新锁定")
	}

	// 2. 验证 adminPwdGuard 的 15 分钟窗口与 15 分钟锁定精确时长
	if adminPwdGuard.max != 5 || adminPwdGuard.window != 15*time.Minute || adminPwdGuard.lock != 15*time.Minute {
		t.Fatalf("adminPwdGuard 配置不符合预期: max=%d window=%v lock=%v",
			adminPwdGuard.max, adminPwdGuard.window, adminPwdGuard.lock)
	}
	now := time.Unix(1_900_000_000, 0)
	for i := 1; i <= 5; i++ {
		if !adminPwdGuard.take(clockID, now) {
			t.Fatalf("第 %d 次尝试应放行", i)
		}
	}
	if adminPwdGuard.take(clockID, now.Add(14*time.Minute+59*time.Second)) {
		t.Fatal("锁定期未满 15 分钟不应放行")
	}
	if !adminPwdGuard.take(clockID, now.Add(15*time.Minute)) {
		t.Fatal("锁定满 15 分钟后应当自动解锁放行")
	}
}

// TestNewAccountGuard 验证对外通用的独立防爆破限流器 AccountGuard：
// 连错达到上限锁定、Blocked 只读查询准确、Reset 清零复位，且与内置登录密码守卫完全独立互不干扰。
func TestNewAccountGuard(t *testing.T) {
	const uid = "test-custom-account-guard-uid"
	t.Cleanup(func() { UserPwdReset(uid) })

	guard := NewAccountGuard(3, time.Minute, 10*time.Minute, 100)
	for i := 1; i <= 3; i++ {
		if !guard.Take(uid) {
			t.Fatalf("自定义限流器第 %d 次尝试不应提前被锁", i)
		}
	}
	if !guard.Blocked(uid) || guard.Take(uid) {
		t.Fatal("自定义限流器连错 3 次后应处于锁定态并拒绝第 4 次")
	}
	if !UserPwdTake(uid) {
		t.Fatal("自定义限流器锁定不应影响内置 UserPwdTake")
	}
	guard.Reset(uid)
	if guard.Blocked(uid) || !guard.Take(uid) {
		t.Fatal("Reset 清零后应重新放行")
	}
}
