package sysauth

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

// TestLoginGuardPairAndIPLock 验证 (IP, 账号) 锁定不远程锁死其他 IP、别名归并防轮换、独立双容量防跨表挤出淘汰及自动解锁。
func TestLoginGuardPairAndIPLock(t *testing.T) {
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	g := NewLoginGuard(100)
	g.nowFn = func() time.Time { return now }

	// 1. 同一 IP 对同一账号（轮换别名但归并到同一规范 user_id）连续失败 5 次触发锁定
	for i := 0; i < userFailLimit-1; i++ {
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
	now = now.Add(userLockDur + time.Second)
	if locked, _, _ := g.Check("10.0.0.1", "superadmin"); locked {
		t.Fatal("锁定期满后应自动解锁")
	}

	// ResetAccount 同时清除登录名与规范 user_id 桶
	for i := 0; i < userFailLimit-1; i++ {
		g.RecordFailure("10.0.0.3", "13800001111", "bob_id")
	}
	g.ResetAccount("10.0.0.3", "13800001111", "bob_id")
	g.RecordFailure("10.0.0.3", "13800001111", "bob_id")
	if locked, _, _ := g.Check("10.0.0.3", "bob_id"); locked {
		t.Fatal("ResetAccount 后仅 1 次失败不应触发锁定")
	}

	// 2. 单 IP 针对不同随机账号 1 分钟内失败 20 次触发 IP 冷却
	for i := 0; i < ipFailLimit; i++ {
		g.RecordFailure("192.168.10.9", fmt.Sprintf("rand-user-%d", i))
	}
	locked, _, reason = g.Check("192.168.10.9", "fresh-user")
	if !locked || reason != "ip" {
		t.Fatalf("单 IP 达到阈值后应触发 IP 锁定，got locked=%v reason=%q", locked, reason)
	}

	// 3. 独立双容量上限防跨表淘汰：撑满 pairBuckets 不能把 ipBuckets 里已锁定的 IP 挤掉
	bounded := NewLoginGuard(30)
	bounded.nowFn = func() time.Time { return now }
	for i := 0; i < ipFailLimit; i++ {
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
		t.Fatalf("LoginGuard 超出单表有界上限: ipSz=%d pairSz=%d", ipSz, pairSz)
	}
}

// TestTruncateRunes 验证审计 user_id 按 UTF-8 字符安全截断至 <=50 字符，不破坏多字节中文。
func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("superadmin", 50); got != "superadmin" {
		t.Fatalf("短串不应被修改: %q", got)
	}
	longASCII := strings.Repeat("a", 80)
	if got := truncateRunes(longASCII, 50); len(got) != 50 {
		t.Fatalf("期望截断至 50 字节，实际 %d", len(got))
	}
	longCN := strings.Repeat("中", 60)
	if got := truncateRunes(longCN, 50); len([]rune(got)) != 50 {
		t.Fatalf("期望截断至 50 个汉字，实际 %d", len([]rune(got)))
	}
}
