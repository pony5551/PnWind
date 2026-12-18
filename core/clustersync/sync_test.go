package clustersync

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
)

func TestLocalBusPublishSubscribeAndPanicIsolation(t *testing.T) {
	bus := NewLocalBus()
	if bus.Mode() != "local" {
		t.Fatalf("期望 mode=local，实际 %q", bus.Mode())
	}

	var count atomic.Int32
	var gotKeys []string
	// 故意注册一个会 panic 的监听器，验证不会阻塞后续健康监听器
	unsubBad := bus.Subscribe(func(Event) {
		panic("boom")
	})
	defer unsubBad()

	unsubGood := bus.Subscribe(func(ev Event) {
		if ev.Topic == TopicSessionRevoke {
			count.Add(1)
			gotKeys = append([]string(nil), ev.Keys...)
		}
	})

	if err := bus.Publish(context.Background(), Event{Topic: TopicSessionRevoke, Keys: []string{"u:alice", "tok1"}}); err != nil {
		t.Fatalf("Publish 失败: %v", err)
	}
	if count.Load() != 1 || len(gotKeys) != 2 || gotKeys[0] != "u:alice" {
		t.Fatalf("订阅者未收到预期事件: count=%d keys=%v", count.Load(), gotKeys)
	}

	// 取消订阅后不再触发
	unsubGood()
	_ = bus.Publish(context.Background(), Event{Topic: TopicSessionRevoke, Keys: []string{"u:bob"}})
	if count.Load() != 1 {
		t.Fatalf("取消订阅后不应再收到事件，实际 count=%d", count.Load())
	}
}

func TestEncodeEventPayloadSizeFallback(t *testing.T) {
	// 构造超大 Keys 切片验证自动退化为无 Keys 全量失效，绝不超过 PostgreSQL 8000B NOTIFY 上限
	keys := make([]string, 0, 500)
	for range 500 {
		keys = append(keys, strings.Repeat("k", 20))
	}
	raw, err := encodeEventPayload(Event{Origin: "node1", Topic: TopicSessionRevoke, Keys: keys})
	if err != nil {
		t.Fatalf("编码失败: %v", err)
	}
	if len(raw) > pgNotifyMaxBytes {
		t.Fatalf("编码载荷超限: len=%d max=%d", len(raw), pgNotifyMaxBytes)
	}
	if strings.Contains(raw, `"k"`) {
		t.Fatalf("超大 Keys 应降级为空 Keys 全量失效，实际: %s", raw)
	}
}

func TestPGNotifyBusValidation(t *testing.T) {
	if _, err := NewPGNotifyBus(nil, ""); err == nil {
		t.Fatal("nil pool 应当报错")
	}
}
