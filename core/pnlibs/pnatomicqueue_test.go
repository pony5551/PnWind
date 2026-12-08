package pnlibs

import (
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// TestPnAtomicQueueMPMCRace 在多生产者多消费者高并发场景下配合 -race 检测无数据竞争、无丢数据与重复消费。
func TestPnAtomicQueueMPMCRace(t *testing.T) {
	const (
		producers   = 4
		consumers   = 4
		perProducer = 2000
		totalItems  = producers * perProducer
	)

	q := NewAtomicQueue[string](0, nil)
	var consumed atomic.Int64
	seen := make([]atomic.Int32, totalItems)

	var pWG sync.WaitGroup
	for p := range producers {
		pWG.Add(1)
		go func(pid int) {
			defer pWG.Done()
			for i := range perProducer {
				id := pid*perProducer + i
				q.Push(fmt.Sprintf("%d", id))
			}
		}(p)
	}

	var cWG sync.WaitGroup
	for range consumers {
		cWG.Add(1)
		go func() {
			defer cWG.Done()
			for {
				v, ok := q.PopWait()
				if !ok {
					return
				}
				var id int
				if _, err := fmt.Sscanf(v, "%d", &id); err != nil || id < 0 || id >= totalItems {
					t.Errorf("收到非法元素值: %q", v)
					continue
				}
				if seen[id].Add(1) != 1 {
					t.Errorf("元素重复消费 id=%d", id)
				}
				consumed.Add(1)
			}
		}()
	}

	pWG.Wait()
	q.Close()
	cWG.Wait()

	if got := consumed.Load(); got != totalItems {
		t.Fatalf("消费总数不匹配: 期望 %d，实际 %d", totalItems, got)
	}
	if q.Size() != 0 {
		t.Fatalf("消费完毕后队列大小应为 0，实际为 %d", q.Size())
	}
}

// TestPnAtomicQueuePopWaitMultiConsumerWakeup 验证多消费者同时休眠等待时，
// 突发推送 2 条消息后唤醒接力生效，不会发生第二条消息的唤醒丢失。
func TestPnAtomicQueuePopWaitMultiConsumerWakeup(t *testing.T) {
	q := NewAtomicQueue[int](0, nil)
	defer q.Close()

	got := make(chan int, 2)
	for range 2 {
		go func() {
			if v, ok := q.PopWait(); ok {
				got <- v
			}
		}()
	}

	// 等待两个消费者都进入 select 休眠态
	time.Sleep(30 * time.Millisecond)

	// 连续快速推送两条消息（第二条 Push 时 sema 缓冲已满，依赖第一位消费者的唤醒接力）
	q.Push(101)
	q.Push(202)

	var vals []int
	deadline := time.After(2 * time.Second)
	for len(vals) < 2 {
		select {
		case v := <-got:
			vals = append(vals, v)
		case <-deadline:
			t.Fatalf("发生多消费者唤醒丢失，仅收到 %d 条消息: %v", len(vals), vals)
		}
	}
}
