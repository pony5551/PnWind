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

func TestMemoryStoreConcurrent(t *testing.T) {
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
