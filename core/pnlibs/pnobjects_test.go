package pnlibs

import (
	"fmt"
	"sync"
	"testing"
)

// TestPnObjectsClearConcurrentStoreAndReentrancy 验证 Clear 释放分片锁后再执行回调（回调内可安全重入对象方法），
// 且与并发 Store 同时执行时计数精确不漂移、无死锁、无竞态。
func TestPnObjectsClearConcurrentStoreAndReentrancy(t *testing.T) {
	objs := NewPnObjects[string, int](NewStringHash())

	var wg sync.WaitGroup
	// 并发写入协程
	for w := range 4 {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for i := range 300 {
				objs.Store(fmt.Sprintf("k-%d-%d", wid, i), i)
			}
		}(w)
	}

	// 并发 Clear 协程，且在回调内重入调用 objs.Size() 与 objs.Load()（若持锁回调必死锁）
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 20 {
			objs.Clear(func(v int) error {
				_ = objs.Size()
				_, _ = objs.Load(fmt.Sprintf("k-0-%d", v))
				return nil
			})
		}
	}()

	wg.Wait()

	// 校验 Size() 与实际元素数完全一致
	actual := 0
	objs.Range(func(_ string, _ int) bool {
		actual++
		return true
	})
	if got := objs.Size(); got != int64(actual) {
		t.Fatalf("并发 Clear 后 Size() 漂移: Size()=%d, 实际元素数=%d", got, actual)
	}
}

// TestPnObjectsExNilSafety 验证 PnObjectsEx 存入 nil 值后 Load/Range/Clear 不发生类型断言 panic。
func TestPnObjectsExNilSafety(t *testing.T) {
	m := NewPnObjectsEx[string, *int]()
	m.Store("nil-key", nil)

	v, ok := m.Load("nil-key")
	if !ok || v != nil {
		t.Fatalf("Load nil 值期望 (nil, true)，实际 (%v, %v)", v, ok)
	}

	count := 0
	m.Range(func(k string, val *int) bool {
		if k == "nil-key" && val == nil {
			count++
		}
		return true
	})
	if count != 1 {
		t.Fatalf("Range 应遍历到 1 个元素，实际 %d", count)
	}

	cleared := 0
	m.Clear(func(_ *int) error {
		cleared++
		return nil
	})
	if cleared != 1 {
		t.Fatalf("Clear 回调应执行 1 次，实际 %d", cleared)
	}
}

// TestPnObjectsRangeReentrancyNoDeadlock 验证 Range 释放分片读锁后再执行回调：
// 回调内对同一 PnObjects（含同一分片）执行 Store / Delete / LoadOrStore 绝不死锁，
// 提前返回 false 立即停止，且并发场景下 Size() 计数保持精确（MCH-39 回归）。
func TestPnObjectsRangeReentrancyNoDeadlock(t *testing.T) {
	objs := NewPnObjects[string, int](NewStringHash())
	for i := range 200 {
		objs.Store(fmt.Sprintf("k-%d", i), i)
	}

	// 1. 回调内直接对当前遍历到的同分片键执行 Delete / Store / LoadOrStore
	visited := 0
	objs.Range(func(k string, v int) bool {
		visited++
		if v%2 == 0 {
			objs.Delete(k)
		} else {
			objs.Store(k, v*10)
			objs.LoadOrStore(k+"-extra", v)
		}
		return true
	})
	if visited < 200 {
		t.Fatalf("期望至少遍历初始 200 个键，实际 %d", visited)
	}

	// 校验 Size() 与实际元素数完全一致
	actual := 0
	objs.Range(func(_ string, _ int) bool {
		actual++
		return true
	})
	if got := objs.Size(); got != int64(actual) {
		t.Fatalf("Range 重入修改后 Size() 不一致: Size()=%d, 实际=%d", got, actual)
	}

	// 2. 验证回调返回 false 立即终止遍历
	stoppedAt := 0
	objs.Range(func(_ string, _ int) bool {
		stoppedAt++
		return stoppedAt < 5
	})
	if stoppedAt != 5 {
		t.Fatalf("Range 返回 false 后应立即停止，期望 5 次，实际 %d 次", stoppedAt)
	}

	// 3. 并发读写 + Range 重入压力测试（配合 -race 验证无竞态、无死锁）
	var wg sync.WaitGroup
	for w := range 4 {
		wg.Add(1)
		go func(wid int) {
			defer wg.Done()
			for i := range 100 {
				key := fmt.Sprintf("c-%d-%d", wid, i)
				objs.Store(key, i)
				if i%3 == 0 {
					objs.Delete(key)
				}
			}
		}(w)
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for range 10 {
			objs.Range(func(k string, v int) bool {
				objs.Store(k, v+1)
				return true
			})
		}
	}()
	wg.Wait()

	finalActual := 0
	objs.Range(func(_ string, _ int) bool {
		finalActual++
		return true
	})
	if got := objs.Size(); got != int64(finalActual) {
		t.Fatalf("并发压力后 Size() 不一致: Size()=%d, 实际=%d", got, finalActual)
	}
}
