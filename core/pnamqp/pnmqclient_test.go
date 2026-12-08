package pnamqp

import (
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestPnMQClientConcurrentCloseUnreachable 验证在 AMQP 服务不可达、客户端尚未就绪时，
// 多协程并发调用 Close() 不会双重关闭 channel panic、不触发 Data Race，且能迅速唤醒并回收重连协程。
func TestPnMQClientConcurrentCloseUnreachable(t *testing.T) {
	// 占用后立即释放一个本机空闲端口，确保端口不可达（Connection Refused）
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("分配测试端口失败: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	client := NewPnMQClient("test-client", "amqp://guest:guest@"+addr+"/", "q", "ex", "topic", "rk")

	// 留少许时间让 handleReconnect 进入连接/重试循环
	time.Sleep(50 * time.Millisecond)

	done := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for range 10 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_ = client.Close()
			}()
		}
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("并发 Close() 超时未返回，存在重连协程泄漏或阻塞")
	}
}

func TestBuildAMQPURLRedacted(t *testing.T) {
	rawURL, safeLogURL := buildAMQPURL(MQConfig{
		Server: "127.0.0.1:5671",
		User:   "admin",
		Pass:   "p@ss:w/rd#123",
		Vhost:  "/prod",
		TLS:    true,
	})
	if !strings.HasPrefix(rawURL, "amqps://") {
		t.Fatalf("开启 TLS 时协议应为 amqps，实际为 %s", rawURL)
	}
	if strings.Contains(safeLogURL, "p@ss") || strings.Contains(safeLogURL, "123") {
		t.Fatalf("脱敏地址不应泄露明文口令: %s", safeLogURL)
	}
	if !strings.Contains(rawURL, "p%40ss") {
		t.Fatalf("口令中的特殊字符应当被正确 URL 编码: %s", rawURL)
	}
}
