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
