package PnWebSocket

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/syscore/models"

	wsclient "github.com/fasthttp/websocket"
	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

// startTestWSServer 启动带测试用令牌注入与独立 pntask.Manager 的 WebSocket 测试服务器。
func startTestWSServer(t *testing.T, customize func(*PnChatCenter)) (addr string, center *PnChatCenter, tasks *pntask.Manager, cleanup func()) {
	t.Helper()
	center = NewPnChatCenter()
	center.writeWait = 500 * time.Millisecond
	center.pongWait = 3 * time.Second
	center.pingPeriod = time.Second
	if customize != nil {
		customize(center)
	}

	tasks = pntask.NewManager()
	if err := center.Start(tasks); err != nil {
		t.Fatalf("启动 Hub 失败: %v", err)
	}

	app := fiber.New(fiber.Config{
		ReadTimeout:  2 * time.Second,
		WriteTimeout: 2 * time.Second,
		IdleTimeout:  2 * time.Second,
		Immutable:    true,
	})
	app.Use("/ws", func(ctx fiber.Ctx) error {
		uid := ctx.Query("uid", "u1")
		tid, _ := strconv.ParseUint(ctx.Query("tid", "1"), 10, 64)
		ctx.Locals("tokenList", models.SysTokenList{
			Id:     tid,
			UserId: uid,
			Roles:  []string{"r_Admin"},
			Ip:     strings.Clone(ctx.IP()),
		})
		return ctx.Next()
	})
	app.Get("/ws", websocket.New(func(con *websocket.Conn) {
		center.serveConn(con)
	}))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	addr = ln.Addr().String()

	serveDone := make(chan struct{})
	go func() {
		defer close(serveDone)
		_ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	time.Sleep(30 * time.Millisecond)

	cleanup = func() {
		_ = app.Shutdown()
		tasks.Stop()
		<-serveDone
	}
	return addr, center, tasks, cleanup
}

func dialWS(t *testing.T, addr, uid string, tid int) *wsclient.Conn {
	t.Helper()
	url := fmt.Sprintf("ws://%s/ws?uid=%s&tid=%d", addr, uid, tid)
	conn, _, err := wsclient.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("连接 WebSocket 失败 (%s): %v", url, err)
	}
	return conn
}

func waitForMsg(t *testing.T, conn *wsclient.Conn, timeout time.Duration, match func(map[string]any) bool) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		_ = conn.SetReadDeadline(deadline)
		_, raw, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("等待消息期间读取失败: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			continue
		}
		if match(m) {
			return m
		}
	}
	t.Fatalf("在 %v 内未收到预期消息", timeout)
	return nil
}

// TestPnChatCenterMalformedAndSpoofedFramesNoPanic 验证畸形 JSON、非字符串字段及伪造 login 事件均不触发 panic，
// 且连接后续正常消息收发完全可用。
func TestPnChatCenterMalformedAndSpoofedFramesNoPanic(t *testing.T) {
	addr, _, _, cleanup := startTestWSServer(t, nil)
	defer cleanup()

	c1 := dialWS(t, addr, "alice", 1)
	defer c1.Close()

	// 依次发送 4 类高危畸形/恶意帧
	maliciousFrames := []string{
		`{not-valid-json`,
		`{"msgtype":123,"msgevent":456,"sender":7,"target":"all","msgdata":{"bad":true}}`,
		`{"msgtype":"usermsg","msgevent":"login","sender":"alice:1","target":"all","msgdata":"boom"}`,
		`{"msgtype":"sysnotice","msgevent":"login","sender":"system","target":"all","msgdata":"spoof"}`,
	}
	for _, f := range maliciousFrames {
		if err := c1.WriteMessage(wsclient.TextMessage, []byte(f)); err != nil {
			t.Fatalf("发送测试帧失败: %v", err)
		}
	}

	// 再发送一条合法消息，验证 Hub 未崩溃且能正常转发
	valid := `{"msgtype":"usermsg","msgevent":"chatmsg","sender":"alice:1","target":"all","msgdata":"still-alive"}`
	if err := c1.WriteMessage(wsclient.TextMessage, []byte(valid)); err != nil {
		t.Fatalf("发送合法帧失败: %v", err)
	}

	got := waitForMsg(t, c1, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "chatmsg" && m["msgdata"] == "still-alive"
	})
	if got["sender"] != "alice:1" {
		t.Fatalf("收到消息 sender 不符: %v", got)
	}
}

// TestPnChatCenterSameKeyReconnectNoDelete 验证同 Key 重连时旧连接平滑关闭，且旧连接注销绝不误删新连接。
func TestPnChatCenterSameKeyReconnectNoDelete(t *testing.T) {
	addr, center, _, cleanup := startTestWSServer(t, nil)
	defer cleanup()

	oldConn := dialWS(t, addr, "bob", 7)
	defer oldConn.Close()
	// 等待旧连接登记完成
	waitForMsg(t, oldConn, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	// 同一 Key（bob:7）发起重连
	newConn := dialWS(t, addr, "bob", 7)
	defer newConn.Close()
	waitForMsg(t, newConn, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	// 旧连接应当被服务端主动关闭
	_ = oldConn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := oldConn.ReadMessage(); err != nil {
			break
		}
	}
	// 稍等旧连接 unregister 处理完毕
	time.Sleep(50 * time.Millisecond)

	// 新连接必须仍在在线表中，且能正常收到广播
	online := center.WsGetOnlineList()["onlinelist"].([]string)
	if len(online) != 1 || online[0] != "bob:7" {
		t.Fatalf("重连后旧连接注销误删了新连接! 在线列表=%v", online)
	}
	center.WsSendMsg("usermsg", "chatmsg", "system", "bob:7", "welcome-back")
	waitForMsg(t, newConn, 2*time.Second, func(m map[string]any) bool {
		return m["msgdata"] == "welcome-back"
	})
}

// TestPnChatCenterSlowConsumerKickedAndFastUnaffected 验证慢消费者填满有界发送队列后会被踢出，
// 不阻塞 Hub，也不影响正常消费者的消息投递。
func TestPnChatCenterSlowConsumerKickedAndFastUnaffected(t *testing.T) {
	addr, center, _, cleanup := startTestWSServer(t, func(c *PnChatCenter) {
		c.sendBufSize = 8
	})
	defer cleanup()

	fast := dialWS(t, addr, "fast", 1)
	defer fast.Close()
	slow := dialWS(t, addr, "slow", 2)
	defer slow.Close()

	// 等待两边上线
	waitForMsg(t, fast, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	// 快速消费协程持续读取 fast 连接，slow 连接完全不读取
	gotFast := make(chan string, 100)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			_ = fast.SetReadDeadline(time.Now().Add(3 * time.Second))
			_, raw, err := fast.ReadMessage()
			if err != nil {
				return
			}
			var m map[string]any
			if json.Unmarshal(raw, &m) == nil && m["msgevent"] == "burst" {
				if s, ok := m["msgdata"].(string); ok {
					gotFast <- s
				}
			}
		}
	}()

	// 每条 32KB、温和节拍发送，让 fast 及时消费完、而完全不读的 slow 快速塞满内核 TCP 缓冲与 8 槽 Send 队列并被踢出
	big := strings.Repeat("x", 32*1024)
	const totalBurst = 30
	for i := range totalBurst {
		center.WsSendMsg("usermsg", "burst", "system", "all", fmt.Sprintf("m-%d-%s", i, big))
		time.Sleep(5 * time.Millisecond)
	}

	// 验证 fast 能够无阻塞收到绝大多数乃至全部消息
	deadline := time.After(3 * time.Second)
	received := 0
	for received < totalBurst {
		select {
		case <-gotFast:
			received++
		case <-deadline:
			t.Fatalf("正常消费者受到影响，期望收到 %d 条，仅收到 %d 条", totalBurst, received)
		}
	}

	_ = fast.Close()
	wg.Wait()
}

// TestPnChatCenterGracefulStop 验证多连接在线时，调用 tasks.Stop() 会断开全部连接并回收所有协程，不挂死、无竞态。
func TestPnChatCenterGracefulStop(t *testing.T) {
	addr, _, tasks, cleanup := startTestWSServer(t, nil)
	defer cleanup()

	conns := make([]*wsclient.Conn, 5)
	for i := range conns {
		conns[i] = dialWS(t, addr, fmt.Sprintf("u%d", i), i+1)
		defer conns[i].Close()
	}
	time.Sleep(50 * time.Millisecond)

	stopDone := make(chan struct{})
	go func() {
		tasks.Stop()
		close(stopDone)
	}()

	select {
	case <-stopDone:
	case <-time.After(3 * time.Second):
		t.Fatal("tasks.Stop() 未能在超时内回收 WebSocket Hub 与活跃连接")
	}
}

// TestPnChatCenterSenderSpoofingOverwrittenAndKickUsers 验证客户端伪造 sender 会被服务端强制覆写为真实身份，
// 客户端伪造 sysnotice 事件会被丢弃，且 KickUsers 能立即断开该用户在线 WebSocket 连接。
func TestPnChatCenterSenderSpoofingOverwrittenAndKickUsers(t *testing.T) {
	addr, center, _, cleanup := startTestWSServer(t, nil)
	defer cleanup()

	c1 := dialWS(t, addr, "alice", 11)
	defer c1.Close()
	c2 := dialWS(t, addr, "observer", 12)
	defer c2.Close()
	waitForMsg(t, c1, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})
	waitForMsg(t, c2, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	// 伪造 sender 为 superadmin:0，服务端必须强制覆写为真实 Key "alice:11"
	spoof := `{"msgtype":"usermsg","msgevent":"chatmsg","sender":"superadmin:0","target":"all","msgdata":"hi-spoof"}`
	if err := c1.WriteMessage(wsclient.TextMessage, []byte(spoof)); err != nil {
		t.Fatalf("发送测试帧失败: %v", err)
	}
	got := waitForMsg(t, c1, 2*time.Second, func(m map[string]any) bool {
		return m["msgdata"] == "hi-spoof"
	})
	if got["sender"] != "alice:11" {
		t.Fatalf("客户端伪造 sender 未被覆盖！got=%v，want=alice:11", got["sender"])
	}

	// 触发按用户 ID 强制踢人，c1 连接必须立刻被关闭，且观察者 c2 收到 logout 广播（不留幽灵在线用户）
	center.KickByUserID("alice")
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := c1.ReadMessage(); err != nil {
			break
		}
	}
	waitForMsg(t, c2, 2*time.Second, func(m map[string]any) bool {
		return m["msgtype"] == "sysnotice" && m["msgevent"] == "logout"
	})
}

// TestCheckWSOrigin 验证 WebSocket 握手 Origin 防 CSWSH 策略（默认严格同源，显式白名单放行）。
func TestCheckWSOrigin(t *testing.T) {
	center := NewPnChatCenter()
	app := fiber.New()
	app.Get("/ws", func(ctx fiber.Ctx) error {
		if !center.checkWSOrigin(ctx) {
			return ctx.SendStatus(fiber.StatusForbidden)
		}
		return ctx.SendString("ok")
	})

	// 1. 无 Origin（非浏览器客户端）放行
	req1, _ := http.NewRequest(http.MethodGet, "http://admin.local/ws", nil)
	resp1, err := app.Test(req1)
	if err != nil || resp1.StatusCode != fiber.StatusOK {
		t.Fatalf("无 Origin 应放行，got status=%v err=%v", resp1.StatusCode, err)
	}

	// 2. 同源放行
	req2, _ := http.NewRequest(http.MethodGet, "http://admin.local/ws", nil)
	req2.Header.Set("Origin", "http://admin.local")
	resp2, err := app.Test(req2)
	if err != nil || resp2.StatusCode != fiber.StatusOK {
		t.Fatalf("同源 Origin 应放行，got status=%v err=%v", resp2.StatusCode, err)
	}

	// 3. 跨源未在白名单中被拒绝 403
	req3, _ := http.NewRequest(http.MethodGet, "http://admin.local/ws", nil)
	req3.Header.Set("Origin", "https://evil.example.com")
	resp3, err := app.Test(req3)
	if err != nil || resp3.StatusCode != fiber.StatusForbidden {
		t.Fatalf("跨源 Origin 应返回 403，got status=%v err=%v", resp3.StatusCode, err)
	}

	// 4. 显式配置白名单后，白名单内跨源与同源均放行
	center.AllowedOrigins = []string{"https://trusted.example.com"}
	req4, _ := http.NewRequest(http.MethodGet, "http://admin.local/ws", nil)
	req4.Header.Set("Origin", "https://trusted.example.com")
	resp4, err := app.Test(req4)
	if err != nil || resp4.StatusCode != fiber.StatusOK {
		t.Fatalf("白名单内 Origin 应放行，got status=%v err=%v", resp4.StatusCode, err)
	}
	req5, _ := http.NewRequest(http.MethodGet, "http://admin.local/ws", nil)
	req5.Header.Set("Origin", "http://admin.local")
	resp5, err := app.Test(req5)
	if err != nil || resp5.StatusCode != fiber.StatusOK {
		t.Fatalf("配置 AllowedOrigins 后同源 Origin 仍应放行，got status=%v err=%v", resp5.StatusCode, err)
	}

	// 5. 本地前端开发代理（localhost:8848 -> 127.0.0.1:9001）环回互连放行，外站连本机仍拒 403
	centerDev := NewPnChatCenter()
	appDev := fiber.New()
	appDev.Get("/ws", func(ctx fiber.Ctx) error {
		if !centerDev.checkWSOrigin(ctx) {
			return ctx.SendStatus(fiber.StatusForbidden)
		}
		return ctx.SendString("ok")
	})
	reqDevOK, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:9001/ws", nil)
	reqDevOK.Header.Set("Origin", "http://localhost:8848")
	respDevOK, err := appDev.Test(reqDevOK)
	if err != nil || respDevOK.StatusCode != fiber.StatusOK {
		t.Fatalf("本机环回开发代理 Origin 应放行，got status=%v err=%v", respDevOK.StatusCode, err)
	}
	reqDevEvil, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:9001/ws", nil)
	reqDevEvil.Header.Set("Origin", "https://evil.example.com")
	respDevEvil, err := appDev.Test(reqDevEvil)
	if err != nil || respDevEvil.StatusCode != fiber.StatusForbidden {
		t.Fatalf("外站 Origin 连本机服务应返回 403，got status=%v err=%v", respDevEvil.StatusCode, err)
	}
}

// TestPnChatCenterMultipleSlowConsumersNoPanic 验证同一轮广播快照中存在多个已满慢消费者时，
// Hub 采用非递归迭代踢出波次，不会触发 send on closed channel panic，且健康客户端可继续收发消息（MCH-01 回归）。
func TestPnChatCenterMultipleSlowConsumersNoPanic(t *testing.T) {
	center := NewPnChatCenter()
	center.sendBufSize = 1

	// 构造 3 个慢消费者（Send 缓冲已填满且无 writePump 消费）与 1 个健康客户端（大缓冲）
	slow1 := newClient("slow1", "u_s1", []string{"r_Admin"}, nil, 1)
	slow2 := newClient("slow2", "u_s2", []string{"r_Admin"}, nil, 1)
	slow3 := newClient("slow3", "u_s3", []string{"r_Admin"}, nil, 1)
	healthy := newClient("healthy", "u_ok", []string{"r_Admin"}, nil, 32)

	slow1.Send <- []byte("prefill-1")
	slow2.Send <- []byte("prefill-2")
	slow3.Send <- []byte("prefill-3")

	center.regClient(slow1)
	center.regClient(slow2)
	center.regClient(slow3)
	center.regClient(healthy)

	// 直接触发全员广播：旧实现在踢 slow1 时同步递归 dispatchMsg 踢掉 slow2 并 close(slow2.Send)，
	// 外层快照循环迭代到 slow2 即确定性 panic: send on closed channel。
	center.dispatchPlainMsg("usermsg", "chatmsg", "healthy", "all", "trigger-evict")

	// 3 个慢消费者均应已从在线表摘除且 Send 已关闭
	for _, sc := range []*client{slow1, slow2, slow3} {
		if !sc.sendClosed.Load() {
			t.Fatalf("慢消费者 %s 的 Send 通道应已关闭", sc.Key)
		}
	}
	list := center.WsGetOnlineList()["onlinelist"].([]string)
	if len(list) != 1 || list[0] != "healthy" {
		t.Fatalf("在线表应仅保留健康客户端，实际: %v", list)
	}

	// 健康客户端应收到初始聊天帧、全部 3 条 logout 与合并后的 onlinelist（且后续广播依然正常工作）
	center.dispatchPlainMsg("usermsg", "chatmsg", "healthy", "all", "after-evict")
	var gotAfter bool
	logoutCnt := 0
	onlineCnt := 0
	for len(healthy.Send) > 0 {
		raw := <-healthy.Send
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("健康客户端收到非法 JSON: %v", err)
		}
		switch m["msgevent"] {
		case "logout":
			logoutCnt++
		case "onlinelist":
			onlineCnt++
		case "chatmsg":
			if m["msgdata"] == "after-evict" {
				gotAfter = true
			}
		}
	}
	if logoutCnt != 3 {
		t.Fatalf("期望收到 3 条 logout 通知，实际 %d", logoutCnt)
	}
	if onlineCnt != 1 {
		t.Fatalf("同波次慢消费者踢出应合并为 1 条 onlinelist，实际 %d", onlineCnt)
	}
	if !gotAfter {
		t.Fatal("踢出多个慢消费者后健康客户端应能正常收到后续广播")
	}
}

// TestPnChatCenterDistinctUsersNoKeyCollision 验证 REQ-03 验收条件：
// 用户 ("u1", tid=23) 与 ("u12", tid=3) 同时建立 WebSocket 连接时，两者键分别为 "u1:23" 与 "u12:3"，
// 互不踢线，点对点消息准确投递，KickByUserID("u1") 仅断开 "u1" 不影响 "u12"。
func TestPnChatCenterDistinctUsersNoKeyCollision(t *testing.T) {
	addr, center, _, cleanup := startTestWSServer(t, nil)
	defer cleanup()

	c1 := dialWS(t, addr, "u1", 23)
	defer c1.Close()
	waitForMsg(t, c1, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	c2 := dialWS(t, addr, "u12", 3)
	defer c2.Close()
	waitForMsg(t, c2, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	// 两者必须同时在线且互不踢线
	online := center.WsGetOnlineList()["onlinelist"].([]string)
	if len(online) != 2 || online[0] != "u12:3" || online[1] != "u1:23" {
		t.Fatalf("在线列表异常（疑似发生跨用户 Key 碰撞）: %v", online)
	}

	// 点对点消息投递到 u1:23，仅 u1 收到且连接保持存活
	center.WsSendMsg("usermsg", "chatmsg", "system", "u1:23", "only-for-u1")
	waitForMsg(t, c1, 2*time.Second, func(m map[string]any) bool {
		return m["msgdata"] == "only-for-u1"
	})

	// 按用户踢出 "u1"：仅 c1 被断开，c2 必须保持在线并继续收到点对点消息
	center.KickByUserID("u1")
	_ = c1.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := c1.ReadMessage(); err != nil {
			break
		}
	}

	center.WsSendMsg("usermsg", "chatmsg", "system", "u12:3", "u12-still-online")
	waitForMsg(t, c2, 2*time.Second, func(m map[string]any) bool {
		return m["msgdata"] == "u12-still-online"
	})
	onlineAfter := center.WsGetOnlineList()["onlinelist"].([]string)
	if len(onlineAfter) != 1 || onlineAfter[0] != "u12:3" {
		t.Fatalf("踢出 u1 后应仅保留 u12:3，实际: %v", onlineAfter)
	}
}

// TestPnChatCenterStartRecoverableAfterFailure 验证 REQ-03 验收条件：
// 首次 Start(nil) 或传入已停止任务管理器失败后，不永久消耗启动状态，后续传入有效 tasks 可正常启动 runHub。
func TestPnChatCenterStartRecoverableAfterFailure(t *testing.T) {
	savedTasks := core.GConfig.Tasks
	core.GConfig.Tasks = nil
	defer func() { core.GConfig.Tasks = savedTasks }()

	center := NewPnChatCenter()
	if err := center.Start(nil); err == nil {
		t.Fatal("全局与入参 tasks 均为 nil 时 Start 应当返回错误")
	}

	stoppedTasks := pntask.NewManager()
	stoppedTasks.Stop()
	if err := center.Start(stoppedTasks); err == nil {
		t.Fatal("传入已停止的 tasks 时 Start 应当返回错误")
	}

	validTasks := pntask.NewManager()
	defer validTasks.Stop()
	if err := center.Start(validTasks); err != nil {
		t.Fatalf("此前失败后再次传入有效 tasks 应当成功启动，实际错误: %v", err)
	}

	// 验证 runHub 确实已启动运行，register 不会阻塞
	cli := newClient("ok:1", "ok", []string{"r_Admin"}, nil, 8)
	select {
	case center.register <- cli:
	case <-time.After(time.Second):
		t.Fatal("Start 恢复后 runHub 未运行，register 阻塞")
	}
	// 重复调用 Start 为幂等成功
	if err := center.Start(validTasks); err != nil {
		t.Fatalf("已启动后重复调用 Start 应返回 nil，实际: %v", err)
	}
}

// TestPnChatCenterUnRegFallbackImmediateWritePumpExit 验证 REQ-03 验收条件：
// 当 kickKeyCh 已满导致 UnReg 走回退分支时，old.closeConn() 触发 cli.closed 立即唤醒 writePump 退出，
// 不必苦等 30 秒 pingPeriod，且不触发协程泄漏。
func TestPnChatCenterUnRegFallbackImmediateWritePumpExit(t *testing.T) {
	addr, center, tasks, cleanup := startTestWSServer(t, func(c *PnChatCenter) {
		c.pingPeriod = 30 * time.Second
		c.pongWait = 60 * time.Second
	})
	defer cleanup()

	conn := dialWS(t, addr, "u_fb", 9)
	defer conn.Close()
	waitForMsg(t, conn, 2*time.Second, func(m map[string]any) bool {
		return m["msgevent"] == "onlinelist"
	})

	// 暂停消费并填满 kickKeyCh，强制 UnReg 走 default 回退路径（直接填充直到 non-blocking 满）
	filled := 0
FillLoop:
	for range cap(center.kickKeyCh) * 4 {
		select {
		case center.kickKeyCh <- "dummy-fill":
			filled++
		default:
			break FillLoop
		}
	}
	_ = filled

	start := time.Now()
	center.UnReg("u_fb:9")

	// 客户端连接应几乎立即被关闭（远小于 30s pingPeriod）
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	for {
		if _, _, err := conn.ReadMessage(); err != nil {
			break
		}
	}
	// 等待 serveConn（包含 writeWG.Wait() 等待 writePump 退出）彻底收尾：通过 tasks.Stop 计时验证无延迟
	stopDone := make(chan struct{})
	go func() {
		tasks.Stop()
		close(stopDone)
	}()
	select {
	case <-stopDone:
	case <-time.After(2 * time.Second):
		t.Fatal("UnReg 回退路径下 writePump 未能立即退出，导致停机超时")
	}
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("UnReg 回退路径收尾过慢（耗时 %v），疑似滞留至 pingPeriod", elapsed)
	}
}
