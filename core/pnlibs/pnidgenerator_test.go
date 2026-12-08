package pnlibs

import (
	"sync"
	"testing"
)

// TestPnIDGeneratorConcurrentStatsRace 验证 Generate 与 GetStats 并发调用在 -race 下无数据竞争，且 ID 全局唯一。
func TestPnIDGeneratorConcurrentStatsRace(t *testing.T) {
	cfg := DefaultConfig()
	cfg.NodeID = 1
	gen, err := NewPnIDGenerator(cfg)
	if err != nil {
		t.Fatalf("初始化生成器失败: %v", err)
	}

	const workers = 4
	const perWorker = 500
	var (
		mu   sync.Mutex
		seen = make(map[int64]struct{}, workers*perWorker)
		wg   sync.WaitGroup
	)

	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range perWorker {
				id, err := gen.Generate()
				if err != nil {
					t.Errorf("Generate 失败: %v", err)
					return
				}
				_ = gen.GetStats()
				mu.Lock()
				if _, dup := seen[id]; dup {
					t.Errorf("生成重复雪花 ID: %d", id)
				}
				seen[id] = struct{}{}
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	stats := gen.GetStats()
	got, _ := stats["generated_count"].(int64)
	if got != workers*perWorker {
		t.Fatalf("generated_count 期望 %d，实际 %d", workers*perWorker, got)
	}
}
