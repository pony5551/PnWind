// 文件职责：测试管理员登录防爆破守卫 AdminLoginGuard 的双维度锁定、并发防 TOCTOU 预占、
// IPv6 /64 归并、每锁定周期审计限频、O(1) 满表淘汰性能与自动解锁行为。
package authservice

import (
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestAdminLoginGuardPairAndIPLock 验证 (IP, 账号) 锁定不远程锁死其他 IP、别名归并防轮换、独立双容量防跨表挤出淘汰及自动解锁。
func TestAdminLoginGuardPairAndIPLock(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	g := NewAdminLoginGuard(100)
	g.nowFn = func() time.Time { return now }

	// 1. 同一 IP 对同一账号（轮换别名但归并到同一规范 user_id）连续失败 5 次触发锁定
	for i := 0; i < adminUserFailLimit-1; i++ {
		g.RecordFailure("10.0.0.1", fmt.Sprintf("alias-%d", i), "superadmin")
		if locked, _, _ := g.Check("10.0.0.1", "superadmin"); locked {
			t.Fatalf("第 %d 次失败不应提前锁定", i+1)
		}
	}
	g.RecordFailure("10.0.0.1", "admin", "superadmin")
	locked, retryAfter, reason := g.Check("10.0.0.1", "SUPERADMIN")
	if !locked || reason != "user" || retryAfter <= 0 {
		t.Fatalf("第 5 次失败后该 IP 下此账号应锁定，got locked=%v reason=%q retryAfter=%v", locked, reason, retryAfter)
	}
	// 其他正常 IP 访问 superadmin 不受外网恶意试探影响（防远程 DoS 锁死超管）
	if locked, _, _ := g.Check("10.0.0.2", "superadmin"); locked {
		t.Fatal("其他来源 IP 不应被远程攻击者的失败尝试锁死")
	}

	// 锁定期满后自动解锁
	now = now.Add(adminUserLockDur + time.Second)
	if locked, _, _ := g.Check("10.0.0.1", "superadmin"); locked {
		t.Fatal("锁定期满后应自动解锁")
	}

	// ResetAccount 同时清除登录名与规范 user_id 桶
	for i := 0; i < adminUserFailLimit-1; i++ {
		g.RecordFailure("10.0.0.3", "13800001111", "bob_id")
	}
	g.ResetAccount("10.0.0.3", "13800001111", "bob_id")
	g.RecordFailure("10.0.0.3", "13800001111", "bob_id")
	if locked, _, _ := g.Check("10.0.0.3", "bob_id"); locked {
		t.Fatal("ResetAccount 后仅 1 次失败不应触发锁定")
	}

	// 2. 单 IP 针对不同随机账号 1 分钟内失败 20 次触发 IP 冷却
	for i := 0; i < adminIPFailLimit; i++ {
		g.RecordFailure("192.168.10.9", fmt.Sprintf("rand-user-%d", i))
	}
	locked, _, reason = g.Check("192.168.10.9", "fresh-user")
	if !locked || reason != "ip" {
		t.Fatalf("单 IP 达到阈值后应触发 IP 锁定，got locked=%v reason=%q", locked, reason)
	}

	// 3. 独立双容量上限防跨表淘汰：撑满 pairBuckets 不能把 ipBuckets 里已锁定的 IP 挤掉
	bounded := NewAdminLoginGuard(30)
	bounded.nowFn = func() time.Time { return now }
	for i := 0; i < adminIPFailLimit; i++ {
		bounded.RecordFailure("203.0.113.5", fmt.Sprintf("spray-%d", i))
	}
	// 用另一 IP 灌入 200 个随机账号撑满 pairBuckets
	for i := 0; i < 200; i++ {
		bounded.RecordFailure("198.51.100.7", fmt.Sprintf("flood-%d", i))
	}
	if locked, _, reason := bounded.Check("203.0.113.5", "any"); !locked || reason != "ip" {
		t.Fatalf("pairBuckets 洪泛不应影响已锁定的 ipBuckets，got locked=%v reason=%q", locked, reason)
	}
	ipSz, pairSz := bounded.Size()
	if ipSz > 30 || pairSz > 30 {
		t.Fatalf("AdminLoginGuard 超出单表有界上限: ipSz=%d pairSz=%d", ipSz, pairSz)
	}
}

// TestAdminLoginGuardConcurrentNoTOCTOU 验证 REQ-02 与 REQ-04 验收条件：
//   - 对同一 (IP, account) 发起 50 路并发登录失败请求（模拟 50ms 慢哈希），通过预检进入口令校验的并发数必须 <= 5；
//   - 触发锁定后连续 100 次被拒请求，ShouldAudit 仅在首个锁定拦截时返回 true（1 次而非 100 次）。
func TestAdminLoginGuardConcurrentNoTOCTOU(t *testing.T) {
	g := NewAdminLoginGuard(1000)

	var passed atomic.Int32
	var auditCount atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			tk := g.TryAcquire("198.51.100.10", "admin")
			defer tk.Release()
			if tk.Locked {
				if tk.ShouldAudit {
					auditCount.Add(1)
				}
				return
			}
			passed.Add(1)
			time.Sleep(50 * time.Millisecond) // 模拟 bcrypt / LDAP 慢校验
			tk.ConfirmFailure()
		}()
	}
	close(start)
	wg.Wait()

	if got := passed.Load(); got != adminUserFailLimit {
		t.Fatalf("50 路并发登录穿透 TOCTOU：期望进入口令校验 %d 次，实际 %d 次", adminUserFailLimit, got)
	}
	// 5 次失败完成后该账号已正式进入 15 分钟锁定态，连续再发 100 次均必须被拦截，且累计 ShouldAudit 至多为 1
	for range 100 {
		tk := g.TryAcquire("198.51.100.10", "admin")
		tk.Release()
		if !tk.Locked || tk.Reason != "user" {
			t.Fatalf("锁定后请求未被拦截: locked=%v reason=%q", tk.Locked, tk.Reason)
		}
		if tk.ShouldAudit {
			auditCount.Add(1)
		}
	}
	if got := auditCount.Load(); got > 1 {
		t.Fatalf("同一锁定周期内 100+ 次被拒请求应至多触发 1 次 db_sys_logopt 审计，实际 %d 次", got)
	}
}

// TestAdminLoginGuardConcurrentAliasNoTOCTOU 验证并发轮换别名（username/phone/email）归并至同一规范 user_id 时同样无 TOCTOU 绕过。
func TestAdminLoginGuardConcurrentAliasNoTOCTOU(t *testing.T) {
	g := NewAdminLoginGuard(1000)

	var passed atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 50 {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			alias := fmt.Sprintf("alias-%d", idx)
			tk := g.TryAcquire("198.51.100.20", alias)
			defer tk.Release()
			if tk.Locked {
				return
			}
			if al := tk.AcquireAlias("superadmin"); al.Locked {
				return
			}
			passed.Add(1)
			time.Sleep(30 * time.Millisecond)
			tk.ConfirmFailure()
		}(i)
	}
	close(start)
	wg.Wait()

	if got := passed.Load(); got > adminUserFailLimit {
		t.Fatalf("并发别名轮换穿透上限：期望 <= %d，实际 %d", adminUserFailLimit, got)
	}
}

// TestAdminLoginGuardIPv6Slash64AndReleaseSemantics 验证 IPv6 /64 归并以及 Release / ReleaseSuccess 语义正确性。
func TestAdminLoginGuardIPv6Slash64AndReleaseSemantics(t *testing.T) {
	now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
	g := NewAdminLoginGuard(1000)
	g.nowFn = func() time.Time { return now }

	// 1. 同一 /64 不同后缀对同一账号失败 5 次 -> 锁定整个 /64 下的该账号
	for i := 1; i <= adminUserFailLimit; i++ {
		ip := "2001:db8:abcd:1::" + strconv.Itoa(i)
		tk := g.TryAcquire(ip, "admin")
		if tk.Locked {
			t.Fatalf("第 %d 次尝试不应提前被拦", i)
		}
		tk.ConfirmFailure()
	}
	tkBlocked := g.TryAcquire("2001:db8:abcd:1::99", "admin")
	if !tkBlocked.Locked || tkBlocked.Reason != "user" {
		t.Fatalf("同 /64 新后缀访问同账号应被锁定，got locked=%v reason=%q", tkBlocked.Locked, tkBlocked.Reason)
	}
	if !tkBlocked.ShouldAudit {
		t.Fatal("首个被锁拦截请求应标记 ShouldAudit=true")
	}
	// 后续 99 次同一锁定周期拦截均不再落库
	for range 99 {
		tkNext := g.TryAcquire("2001:db8:abcd:1::88", "admin")
		if !tkNext.Locked || tkNext.ShouldAudit {
			t.Fatalf("锁定周期内后续拦截不应重复写审计表: locked=%v shouldAudit=%v", tkNext.Locked, tkNext.ShouldAudit)
		}
	}

	// 2. 同一 /64 不同后缀针对不同账号失败 20 次 -> 触发单 IP(/64) 冷却
	for i := 1; i <= adminIPFailLimit; i++ {
		ip := "2001:db8:abcd:2::" + strconv.Itoa(i)
		g.RecordFailure(ip, fmt.Sprintf("spray-%d", i))
	}
	if locked, _, reason := g.Check("2001:db8:abcd:2::ff", "fresh"); !locked || reason != "ip" {
		t.Fatalf("同 /64 达 IP 失败上限后新后缀应被拦，got locked=%v reason=%q", locked, reason)
	}

	// 3. Release() 归还在途额度不计失败（模拟 DB 报错/停用账号/待输二次密码）
	for range 10 {
		tk := g.TryAcquire("198.51.100.30", "ops")
		if tk.Locked {
			t.Fatal("未失败且已 Release 的请求不应触发锁定")
		}
		tk.Release()
	}
	if ipSz, pairSz := g.Size(); ipSz < 2 || pairSz == 0 {
		t.Fatalf("意外清空了其他测试桶: ip=%d pair=%d", ipSz, pairSz)
	}

	// 4. ReleaseSuccess() 清除 (IP, account) 失败计数，但保留单 IP 对其他账号的历史失败计数
	for range adminUserFailLimit - 1 {
		tk := g.TryAcquire("198.51.100.31", "alice")
		tk.ConfirmFailure()
	}
	tkOK := g.TryAcquire("198.51.100.31", "alice")
	if tkOK.Locked {
		t.Fatal("第 5 次尝试本身应允许进入校验")
	}
	tkOK.ReleaseSuccess()
	// 成功后再次失败 1 次不应立即锁定
	tkAfter := g.TryAcquire("198.51.100.31", "alice")
	if tkAfter.Locked {
		t.Fatal("ReleaseSuccess 后账号失败计数应已清零")
	}
	tkAfter.ConfirmFailure()
	if locked, _, _ := g.Check("198.51.100.31", "alice"); locked {
		t.Fatal("ReleaseSuccess 后仅失败 1 次不应锁定")
	}
}

// BenchmarkAdminLoginGuardRecordFailureFull50k 基准测试 REQ-02 验收条件：
// 灌满 50,000 条 pairBuckets 后持续压测 RecordFailure，单次耗时须远低于 50µs。
func BenchmarkAdminLoginGuardRecordFailureFull50k(b *testing.B) {
	g := NewAdminLoginGuard(adminGuardMaxEntries)
	baseNow := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	g.nowFn = func() time.Time { return baseNow }

	// 预先灌满 50,000 条活跃 pairBuckets（含部分锁定项模拟最坏场景）
	for i := range adminGuardMaxEntries {
		ip := fmt.Sprintf("10.%d.%d.%d", (i>>16)&0xff, (i>>8)&0xff, i&0xff)
		g.RecordFailure(ip, "u-"+strconv.Itoa(i))
	}
	// 额外锁定 100 个账号确保 protectList 非空
	for i := range 100 {
		for range adminUserFailLimit {
			g.RecordFailure("203.0.113.99", "locked-"+strconv.Itoa(i))
		}
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		g.RecordFailure("198.51.100.77", "bench-"+strconv.Itoa(i))
	}
}
