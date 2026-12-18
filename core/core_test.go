package core

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func TestNewSysConfigDefaults(t *testing.T) {
	cfg := NewSysConfig()
	if cfg.Fiber.BodyLimit != defaultBodyLimit {
		t.Fatalf("默认 BodyLimit 应为 %d，实际为 %d", defaultBodyLimit, cfg.Fiber.BodyLimit)
	}
	if cfg.Fiber.ReadTimeout != defaultReadTimeout {
		t.Fatalf("默认 ReadTimeout 应为 %v，实际为 %v", defaultReadTimeout, cfg.Fiber.ReadTimeout)
	}
	if cfg.Fiber.WriteTimeout != defaultWriteTimeout {
		t.Fatalf("默认 WriteTimeout 应为 %v，实际为 %v", defaultWriteTimeout, cfg.Fiber.WriteTimeout)
	}
	if cfg.Fiber.IdleTimeout != defaultIdleTimeout {
		t.Fatalf("默认 IdleTimeout 应为 %v，实际为 %v", defaultIdleTimeout, cfg.Fiber.IdleTimeout)
	}
	if cfg.Fiber.Concurrency != defaultConcurrency {
		t.Fatalf("默认 Concurrency 应为 %d，实际为 %d", defaultConcurrency, cfg.Fiber.Concurrency)
	}
	if !cfg.Fiber.Immutable {
		t.Fatal("默认 Fiber.Immutable 应为 true，防止零拷贝跨请求数据污染")
	}
	if cfg.Debug {
		t.Fatal("默认 Debug 应为 false，避免生产环境暴露调试能力")
	}
	if cfg.Fiber.ServerHeader != "" {
		t.Fatalf("默认 ServerHeader 应为空以隐藏服务指纹，实际为 %q", cfg.Fiber.ServerHeader)
	}
	if cfg.ServerVersion != BuildVersion || cfg.ServerVersion == "1.0.0" {
		t.Fatalf("默认 ServerVersion 应与 BuildVersion (%q) 一致，实际为 %q", BuildVersion, cfg.ServerVersion)
	}
}

// TestReadyzProbe 验证 /readyz 在数据库健康时返回 200、数据库不可用时返回 503 db_unavailable，
// 且 2 秒探活缓存会合并高频连续探针请求，避免压垮数据库。
func TestReadyzProbe(t *testing.T) {
	var calls atomic.Int32
	appOK := fiber.New()
	appOK.Get("/readyz", newReadyzHandler(func(_ context.Context) error {
		calls.Add(1)
		return nil
	}))
	for range 3 {
		req, _ := http.NewRequest(http.MethodGet, "/readyz", nil)
		resp, err := appOK.Test(req)
		if err != nil {
			t.Fatalf("请求 /readyz 失败: %v", err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != fiber.StatusOK || string(body) != "ok" {
			t.Fatalf("健康状态期望 200 ok，实际 %d %q", resp.StatusCode, string(body))
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("2 秒缓存窗口内 3 次探针应仅执行 1 次 DB Ping，实际 %d 次", got)
	}

	appFail := fiber.New()
	appFail.Get("/readyz", newReadyzHandler(func(_ context.Context) error {
		return errors.New("connection refused")
	}))
	req, _ := http.NewRequest(http.MethodGet, "/readyz", nil)
	resp, err := appFail.Test(req)
	if err != nil {
		t.Fatalf("请求故障 /readyz 失败: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != fiber.StatusServiceUnavailable || string(body) != "db_unavailable" {
		t.Fatalf("数据库故障期望 503 db_unavailable，实际 %d %q", resp.StatusCode, string(body))
	}
}

// TestSecurityHeadersAndNoServerHeader 验证内核默认下发 3 项安全响应头且不泄露 Server 指纹。
func TestSecurityHeadersAndNoServerHeader(t *testing.T) {
	cfg := NewSysConfig()
	app := fiber.New(cfg.Fiber)
	app.Use(recoverPanic, securityHeaders, requestID, accessLog, recoverPanic)
	app.Get("/ping", func(c fiber.Ctx) error {
		return c.SendString("pong")
	})

	req, _ := http.NewRequest(http.MethodGet, "/ping", nil)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("请求测试失败: %v", err)
	}
	defer resp.Body.Close()

	if got := resp.Header.Get("Server"); got != "" {
		t.Errorf("不应下发 Server 响应头，实际为 %q", got)
	}
	if got := resp.Header.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q，期望 nosniff", got)
	}
	if got := resp.Header.Get("X-Frame-Options"); got != "SAMEORIGIN" {
		t.Errorf("X-Frame-Options = %q，期望 SAMEORIGIN", got)
	}
	if got := resp.Header.Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy = %q，期望 strict-origin-when-cross-origin", got)
	}
}

// TestApplyTrustProxyConfig 验证 L7 反向代理信任链强制校验可信网段、禁止与 ProxyProtocol 冲突并正确配置 Fiber。
func TestApplyTrustProxyConfig(t *testing.T) {
	// 缺少 TrustedProxies 拒绝启动
	c1 := NewSysConfig()
	c1.TrustProxyHeader = "X-Forwarded-For"
	if err := c1.applyTrustProxyConfig(); err == nil {
		t.Fatal("未配置 TrustedProxies 时应拒绝启动")
	}

	// 非法网段拒绝启动
	c2 := NewSysConfig()
	c2.TrustProxyHeader = "X-Forwarded-For"
	c2.TrustedProxies = []string{"not-an-ip"}
	if err := c2.applyTrustProxyConfig(); err == nil {
		t.Fatal("非法 TrustedProxies 应拒绝启动")
	}

	// 同时开启 ProxyProtocol 与 TrustProxyHeader 拒绝启动
	c3 := NewSysConfig()
	c3.ProxyProtocol = true
	c3.TrustProxyHeader = "X-Real-IP"
	c3.TrustedProxies = []string{"10.0.0.1"}
	if err := c3.applyTrustProxyConfig(); err == nil {
		t.Fatal("同时开启 ProxyProtocol 与 TrustProxyHeader 应拒绝启动")
	}

	// 合法配置正确写入 Fiber
	c4 := NewSysConfig()
	c4.TrustProxyHeader = "X-Forwarded-For"
	c4.TrustedProxies = []string{"10.0.0.0/8", "127.0.0.1/32"}
	if err := c4.applyTrustProxyConfig(); err != nil {
		t.Fatalf("合法 L7 代理配置不应报错: %v", err)
	}
	if !c4.Fiber.TrustProxy || !c4.Fiber.EnableIPValidation || c4.Fiber.ProxyHeader != "X-Forwarded-For" || len(c4.Fiber.TrustProxyConfig.Proxies) != 2 {
		t.Fatalf("Fiber L7 代理配置未按预期装配: %+v", c4.Fiber)
	}
}

// TestFiberShutdownWithSlowAndIdleConns 验证配置了 ReadTimeout/IdleTimeout 后，
// 面对慢速半开连接与空闲 Keep-Alive 连接时，无超时 app.Shutdown() 也能按超时收敛退出，不会永久挂死。
func TestFiberShutdownWithSlowAndIdleConns(t *testing.T) {
	app := fiber.New(fiber.Config{
		ReadTimeout:  150 * time.Millisecond,
		WriteTimeout: 200 * time.Millisecond,
		IdleTimeout:  150 * time.Millisecond,
		BodyLimit:    defaultBodyLimit,
		Immutable:    true,
	})
	app.Get("/livez", livez)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	addr := ln.Addr().String()

	serveDone := make(chan error, 1)
	go func() {
		serveDone <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	// 等待服务可接收连接
	time.Sleep(30 * time.Millisecond)

	// 1. 慢速半开连接（Slowloris）：只发送不完整的 HTTP 请求头
	slowConn, err := net.DialTimeout("tcp", addr, time.Second)
	if err != nil {
		t.Fatalf("连接慢速客户端失败: %v", err)
	}
	defer slowConn.Close()
	_, _ = slowConn.Write([]byte("GET /livez HTTP/1.1\r\nHost: localhost\r\n"))

	// 2. 空闲 Keep-Alive 连接：完成一次请求后保持连接空闲
	client := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: false},
		Timeout:   2 * time.Second,
	}
	defer client.CloseIdleConnections()
	resp, err := client.Get("http://" + addr + "/livez")
	if err != nil {
		t.Fatalf("Keep-Alive 请求失败: %v", err)
	}
	_, _ = io.ReadAll(resp.Body)
	resp.Body.Close()

	// 触发无超时 Shutdown，应当在连接超时后迅速返回
	shutdownDone := make(chan error, 1)
	go func() {
		shutdownDone <- app.Shutdown()
	}()

	select {
	case err := <-shutdownDone:
		if err != nil {
			t.Fatalf("Shutdown 返回错误: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Shutdown 在存在慢速/空闲连接时挂死超时")
	}

	select {
	case err := <-serveDone:
		_ = err
	case <-time.After(time.Second):
		t.Fatal("app.Listener 未在 Shutdown 后退出")
	}
}

// TestFiberBodyLimit10MB 验证默认 10MB BodyLimit 拒绝超大请求体（HTTP 413），同时允许合法大小请求通过。
func TestFiberBodyLimit10MB(t *testing.T) {
	cfg := NewSysConfig()
	cfg.Fiber.ReadTimeout = 2 * time.Second
	cfg.Fiber.WriteTimeout = 2 * time.Second
	cfg.Fiber.IdleTimeout = time.Second
	app := fiber.New(cfg.Fiber)
	app.Post("/upload", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	addr := ln.Addr().String()
	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	defer func() {
		_ = app.Shutdown()
		<-serveDone
	}()
	time.Sleep(30 * time.Millisecond)

	client := &http.Client{Timeout: 3 * time.Second}

	// 超过 10MB 的请求体必须被拦截返回 HTTP 413（或被连接端拒绝写满）
	oversize := bytes.Repeat([]byte("a"), defaultBodyLimit+1)
	resp, err := client.Post("http://"+addr+"/upload", "application/octet-stream", bytes.NewReader(oversize))
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode != fiber.StatusRequestEntityTooLarge {
			t.Fatalf("超限请求体期望 HTTP 413，实际为 %d", resp.StatusCode)
		}
	}

	// 合法大小请求正常通过
	okResp, err := client.Post("http://"+addr+"/upload", "text/plain", strings.NewReader("hello"))
	if err != nil {
		t.Fatalf("合法请求失败: %v", err)
	}
	defer okResp.Body.Close()
	if okResp.StatusCode != fiber.StatusOK {
		t.Fatalf("合法请求体期望 HTTP 200，实际为 %d", okResp.StatusCode)
	}
}
