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
	if !g2.take("c", next) || !g2.take("c", next) {
		t.Fatal("上一轮的窗口过了，应当从头算")
	}
	if g2.blocked("c", next) {
		t.Fatal("新的一轮只错了 2 次，不该锁")
	}
}

// 表满了：新来的键记不下来就不让试，已经在表里的照常；过期的项清掉以后新键又能进来。
func TestFailGuardFull(t *testing.T) {
	g := failGuard{max: 3, window: time.Minute, lock: 10 * time.Minute, limit: 2}
	now := time.Unix(1_800_000_000, 0)
	if !g.take("a", now) || !g.take("b", now) {
		t.Fatal("表没满，应当放行")
	}
	if g.take("c", now) {
		t.Fatal("表满了，新来的键不该放行")
	}
	if !g.take("a", now) {
		t.Fatal("已经在表里的键应当照常")
	}
	// a、b 的窗口都过了：清掉以后 c 进得来
	if !g.take("c", now.Add(2*time.Minute)) {
		t.Fatal("过期的项清掉以后，新键应当进得来")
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
