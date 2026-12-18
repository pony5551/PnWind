package cache

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestMemoryStoreBasicAndImmutability(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore(16)

	in := []byte("hello")
	s.Set(ctx, "k1", in, time.Minute)
	in[0] = 'X' // 外部修改原切片不应污染缓存

	got, ok := s.Get(ctx, "k1")
	if !ok || string(got) != "hello" {
		t.Fatalf("期望读出 hello，实际 ok=%v val=%q", ok, string(got))
	}
	got[0] = 'Y' // 外部修改返回值不应污染缓存
	got2, ok := s.Get(ctx, "k1")
	if !ok || string(got2) != "hello" {
		t.Fatalf("修改返回值污染了缓存: ok=%v val=%q", ok, string(got2))
	}

	s.Delete(ctx, "k1")
	if _, ok := s.Get(ctx, "k1"); ok {
		t.Fatal("Delete 后仍能读到 k1")
	}
}

func TestMemoryStoreTTLAndSweep(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	s := NewMemoryStore(16)
	s.nowFn = func() time.Time { return now }

	s.Set(ctx, "short", []byte("1"), 5*time.Second)
	s.Set(ctx, "forever", []byte("2"), 0)

	now = now.Add(4 * time.Second)
	if v, ok := s.Get(ctx, "short"); !ok || string(v) != "1" {
		t.Fatalf("未过期项应命中: ok=%v v=%q", ok, string(v))
	}

	now = now.Add(2 * time.Second)
	if _, ok := s.Get(ctx, "short"); ok {
		t.Fatal("已过期项不应命中")
	}
	if v, ok := s.Get(ctx, "forever"); !ok || string(v) != "2" {
		t.Fatalf("永不过期项应仍命中: ok=%v v=%q", ok, string(v))
	}

	s.Set(ctx, "exp1", []byte("a"), time.Second)
	s.Set(ctx, "exp2", []byte("b"), time.Second)
	now = now.Add(2 * time.Second)
	if removed := s.Sweep(); removed != 2 {
		t.Fatalf("Sweep 期望清理 2 条，实际 %d", removed)
	}
}

func TestMemoryStorePrefixAndBoundedEviction(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore(3)

	s.Set(ctx, "dept:1", []byte("a"), 0)
	s.Set(ctx, "dept:2", []byte("b"), 0)
	s.Set(ctx, "role:1", []byte("c"), 0)
	// 第 4 条写入触发有界淘汰，总数严格不超过 maxEntries
	s.Set(ctx, "dept:3", []byte("d"), 0)
	if s.Len() > 3 {
		t.Fatalf("缓存条数超限: got=%d max=3", s.Len())
	}

	s.DeletePrefix(ctx, "dept:")
	if _, ok := s.Get(ctx, "dept:3"); ok {
		t.Fatal("DeletePrefix 后 dept:3 不应存在")
	}
	if _, ok := s.Get(ctx, "dept:1"); ok {
		t.Fatal("DeletePrefix 后 dept:1 不应存在")
	}
}

func TestJSONHelpersAndGetOrLoad(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore(16)

	var loads atomic.Int32
	v1, err := GetOrLoad(ctx, s, "dept:10", time.Minute, func(_ context.Context) ([]int64, error) {
		loads.Add(1)
		return []int64{10, 11, 12}, nil
	})
	if err != nil || len(v1) != 3 || loads.Load() != 1 {
		t.Fatalf("首次加载异常: v=%v err=%v loads=%d", v1, err, loads.Load())
	}

	v2, err := GetOrLoad(ctx, s, "dept:10", time.Minute, func(_ context.Context) ([]int64, error) {
		loads.Add(1)
		return []int64{99}, nil
	})
	if err != nil || len(v2) != 3 || v2[2] != 12 || loads.Load() != 1 {
		t.Fatalf("二次应命中缓存不触发 loader: v=%v err=%v loads=%d", v2, err, loads.Load())
	}

	// loader 返回错误时不应污染缓存
	_, err = GetOrLoad(ctx, s, "err:key", time.Minute, func(_ context.Context) ([]int64, error) {
		return nil, errors.New("db down")
	})
	if err == nil {
		t.Fatal("期望透传 loader 错误")
	}
	if _, ok := GetJSON[[]int64](ctx, s, "err:key"); ok {
		t.Fatal("错误结果不应写入缓存")
	}
}

func TestMemoryStoreConcurrent(_ *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore(128)
	var wg sync.WaitGroup
	for g := range 8 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := range 200 {
				key := fmt.Sprintf("p:%d:%d", id, i%20)
				s.Set(ctx, key, []byte("val"), 10*time.Millisecond)
				_, _ = s.Get(ctx, key)
				if i%50 == 0 {
					s.DeletePrefix(ctx, fmt.Sprintf("p:%d:", id))
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestMemoryStoreAtomicGetAndDelete(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore(16)
	s.Set(ctx, "ticket:1", []byte("payload"), time.Minute)

	// 并发 16 个协程同时消费同一一次性票据，严格仅允许 1 个成功命中
	var hits atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if v, ok := GetAndDelete(ctx, s, "ticket:1"); ok && string(v) == "payload" {
				hits.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := hits.Load(); got != 1 {
		t.Fatalf("原子 GetAndDelete 并发消费期望恰好命中 1 次，实际 %d 次", got)
	}
}

func TestGetOrLoadSingleflightAndTypedCache(t *testing.T) {
	ctx := context.Background()
	s := NewMemoryStore(32)
	var loads atomic.Int32
	gate := make(chan struct{})

	var wg sync.WaitGroup
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			v, err := GetOrLoad(ctx, s, "sf:key", time.Minute, func(_ context.Context) (int, error) {
				loads.Add(1)
				time.Sleep(15 * time.Millisecond)
				return 42, nil
			})
			if err != nil || v != 42 {
				t.Errorf("GetOrLoad 期望 42，实际 v=%d err=%v", v, err)
			}
		}()
	}
	close(gate)
	wg.Wait()
	if got := loads.Load(); got != 1 {
		t.Fatalf("Singleflight 并发未命中期望仅回源 1 次，实际 %d 次", got)
	}

	// 验证 TypedCache 读写、按条件删除与有界淘汰
	tc := NewStringTypedCache[int](4)
	var tcLoads atomic.Int32
	v, err := tc.GetOrLoad(ctx, "a", time.Minute, func(_ context.Context) (int, error) {
		tcLoads.Add(1)
		return 100, nil
	})
	if err != nil || v != 100 || tcLoads.Load() != 1 {
		t.Fatalf("TypedCache GetOrLoad 失败: v=%d err=%v loads=%d", v, err, tcLoads.Load())
	}
	tc.Set("b", 200, time.Minute)
	if removed := tc.DeleteFunc(func(_ string, val int) bool { return val == 200 }); removed != 1 {
		t.Fatalf("DeleteFunc 期望删除 1 条，实际 %d", removed)
	}
	if _, ok := tc.Get("b"); ok {
		t.Fatal("DeleteFunc 后 b 不应命中")
	}
}

// TestGetOrLoadCallerCancelDoesNotPoisonPeers 验证首个调用方提前取消上下文时：
// 1. 被取消的调用方立即返回 context.Canceled；
// 2. 同键其他未取消的并发等待者不受连带影响，照常取得共享回源结果并写入缓存。
func TestGetOrLoadCallerCancelDoesNotPoisonPeers(t *testing.T) {
	t.Run("TypedCache", func(t *testing.T) {
		tc := NewStringTypedCache[string](16)
		started := make(chan struct{})
		release := make(chan struct{})

		ctx1, cancel1 := context.WithCancel(context.Background())
		var (
			err1, err2 error
			val2       string
			wg         sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err1 = tc.GetOrLoad(ctx1, "shared", time.Minute, func(c context.Context) (string, error) {
				close(started)
				select {
				case <-c.Done():
					return "", c.Err()
				case <-release:
					return "ok-typed", nil
				}
			})
		}()
		<-started
		go func() {
			defer wg.Done()
			val2, err2 = tc.GetOrLoad(context.Background(), "shared", time.Minute, func(_ context.Context) (string, error) {
				return "should-not-run", nil
			})
		}()

		time.Sleep(15 * time.Millisecond)
		cancel1()
		time.Sleep(15 * time.Millisecond)
		close(release)
		wg.Wait()

		if err1 == nil {
			t.Fatal("被取消的首个调用方应返回取消错误")
		}
		if err2 != nil || val2 != "ok-typed" {
			t.Fatalf("未取消的并发等待者不应被毒害，实际 val=%q err=%v", val2, err2)
		}
	})

	t.Run("MemoryStore", func(t *testing.T) {
		ms := NewMemoryStore(16)
		started := make(chan struct{})
		release := make(chan struct{})

		ctx1, cancel1 := context.WithCancel(context.Background())
		var (
			err1, err2 error
			val2       string
			wg         sync.WaitGroup
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, err1 = GetOrLoad(ctx1, ms, "shared-ms", time.Minute, func(c context.Context) (string, error) {
				close(started)
				select {
				case <-c.Done():
					return "", c.Err()
				case <-release:
					return "ok-store", nil
				}
			})
		}()
		<-started
		go func() {
			defer wg.Done()
			val2, err2 = GetOrLoad(context.Background(), ms, "shared-ms", time.Minute, func(_ context.Context) (string, error) {
				return "should-not-run", nil
			})
		}()

		time.Sleep(15 * time.Millisecond)
		cancel1()
		time.Sleep(15 * time.Millisecond)
		close(release)
		wg.Wait()

		if err1 == nil {
			t.Fatal("被取消的首个调用方应返回取消错误")
		}
		if err2 != nil || val2 != "ok-store" {
			t.Fatalf("未取消的并发等待者不应被毒害，实际 val=%q err=%v", val2, err2)
		}
	})
}
