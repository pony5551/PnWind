// Package PnWebSocket 提供基于 Fiber WebSocket 的实时消息中心（/ws）。
//
// 并发与生命周期约定：
//   - 单一 Hub 协程（由 pntask.Manager.Go 托管）独占管理所有在线连接表写入、广播分发与慢消费者踢出，
//     Hub 内只做内存操作与非阻塞投递，严禁执行任何网络 I/O，彻底杜绝队头阻塞。
//   - 每条客户端连接由 1 个 readPump + 1 个 writePump 协程组成：readPump 独占读操作并设置读上限与 Pong 超时，
//     writePump 独占写操作并定时发送 Ping 与带超时的写帧，满足底层 websocket.Conn 单读单写并发契约。
//   - 进程优雅退出时，Tasks.Stop() 关闭 Quit 通道，Hub 停止接收新连接、关闭所有在线客户端发送通道并等待
//     全部读写协程收尾完毕后返回，确保被 Fiber Hijack 的 WebSocket 连接无协程/句柄泄漏。
//
// 文件职责（hub.go）：PnChatCenter 事件主循环、在线客户端表、慢消费者延迟踢出与广播分发（登录通知至多 2 次 JSON 序列化）。
package PnWebSocket

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/core/util"

	"github.com/gofiber/contrib/v3/websocket"
)

const (
	SecWebsocketProtocol = "Sec-Websocket-Protocol"

	wsReadLimit      = 64 << 10         // 64KB 单消息上限，防止恶意超大帧导致 OOM
	wsWriteWait      = 10 * time.Second // 单次写帧超时，防止慢/半开连接永久阻塞写协程
	wsPongWait       = 60 * time.Second // 读超时，配合 Ping/Pong 自动回收死连接
	wsPingPeriod     = 45 * time.Second // 心跳间隔，必须小于 wsPongWait
	wsSendBufferSize = 64               // 每连接有界发送缓冲，满则踢出慢消费者
	wsHubBufferSize  = 256              // Hub 广播/发送命令缓冲容量
	wsDBTimeout      = 15 * time.Second // 握手阶段查询与更新令牌表的数据库超时

	// WsCloseSessionRevoked RFC 6455 应用私有关闭码（4000-4999）：表示服务端主动吊销该用户会话（顶号、改权、禁用或强制下线），
	// 前端收到该关闭码可即时提示并跳转登录，不再盲目重连。
	WsCloseSessionRevoked = 4001
)

// PnChatCenter 维护所有 WebSocket 在线客户端与事件转发中心。
type PnChatCenter struct {
	clientsMu sync.RWMutex
	clients   map[string]*client

	register   chan *client
	unregister chan *client
	broadcast  chan wsBroadcastItem
	sendCh     chan hubSendReq
	kickUserCh chan string
	kickKeyCh  chan string

	// 停机与启动协调：stateMu 保护 started、stopping 与 pumpWG.Add，
	// 避免首次 Start 失败后永久锁死，以及在 pumpWG.Wait 期间并发 Add 引发 panic。
	stateMu  sync.Mutex
	started  bool
	stopping bool
	done     chan struct{}
	pumpWG   sync.WaitGroup

	// 慢消费者延迟踢出队列（严格仅由 runHub 单协程独占读写，无需额外加锁）：
	// 广播遍历快照期间遇到慢消费者只从在线表摘除、关闭 Send 并暂存至 pendingKicks，
	// 待当前广播循环结束后由 drainPendingKicks 迭代发出 logout 与合并后的 onlinelist，
	// 防止重入 dispatchMsg 导致外层旧快照向已关闭通道发送（send on closed channel）及 O(K^2) 广播放大。
	pendingKicks  []*client
	drainingKicks bool

	// 可配置的超时、队列与安全策略参数（单测可覆盖为短超时以加速验证）
	AllowedOrigins []string // 允许跨域升级 WebSocket 的 Origin 白名单；为空时严格强制同源（Origin.Host == Host）
	readLimit      int64
	writeWait      time.Duration
	pongWait       time.Duration
	pingPeriod     time.Duration
	sendBufSize    int
}

// globalCenter 持有进程中通过 UseWebSocket 挂载的默认消息中心实例，供会话吊销时即时踢断在线 WS 连接。
var globalCenter atomic.Pointer[PnChatCenter]

// KickGlobalUsers 断开指定 userID 列表在默认 WebSocket 消息中心上的所有连接。
func KickGlobalUsers(userIDs []string) {
	center := globalCenter.Load()
	if center == nil {
		return
	}
	for _, uid := range userIDs {
		center.KickByUserID(uid)
	}
}

// NewPnChatCenter 创建 WebSocket 消息中心实例。
func NewPnChatCenter() *PnChatCenter {
	return &PnChatCenter{
		clients:     make(map[string]*client),
		register:    make(chan *client),
		unregister:  make(chan *client, 64),
		broadcast:   make(chan wsBroadcastItem, wsHubBufferSize),
		sendCh:      make(chan hubSendReq, wsHubBufferSize),
		kickUserCh:  make(chan string, 64),
		kickKeyCh:   make(chan string, 64),
		done:        make(chan struct{}),
		readLimit:   wsReadLimit,
		writeWait:   wsWriteWait,
		pongWait:    wsPongWait,
		pingPeriod:  wsPingPeriod,
		sendBufSize: wsSendBufferSize,
	}
}

// Reg 兼容导出的客户端登记方法（仅供外部手动集成时使用，WebSocket 接入流程由 Hub 自动登记）。
func (c *PnChatCenter) Reg(sKey string, connection *websocket.Conn) {
	log.Println("Reg:", sKey)
	cli := newClient(sKey, "", nil, connection, c.sendBufSize)
	c.clientsMu.Lock()
	old := c.clients[sKey]
	c.clients[sKey] = cli
	c.clientsMu.Unlock()
	if old != nil && old != cli {
		old.closeConn()
	}
}

// UnReg 兼容导出的客户端注销方法；若 Hub 正在运行则经 Hub 通道安全关闭并移除，避免并发写通道竞态。
// 若 kickKeyCh 已满走回退路径，先摘表再在锁外调用 old.closeConn()（内部触发 old.closed 立即唤醒 writePump 退出，
// 而不跨协程关闭 old.Send，保持 Hub 对 Send 通道的独占关闭契约）。
func (c *PnChatCenter) UnReg(sKey string) {
	log.Println("UnReg:", sKey)
	select {
	case c.kickKeyCh <- sKey:
	case <-c.done:
	default:
		var old *client
		c.clientsMu.Lock()
		if cur, ok := c.clients[sKey]; ok {
			delete(c.clients, sKey)
			old = cur
		}
		c.clientsMu.Unlock()
		if old != nil {
			old.closeConn()
		}
	}
}

// KickByUserID 断开指定 userID 名下的全部 WebSocket 连接（可用于账号禁用、改密或强踢下线）。
func (c *PnChatCenter) KickByUserID(userID string) {
	if userID == "" {
		return
	}
	select {
	case c.kickUserCh <- userID:
	case <-c.done:
	}
}

/*
消息约定：
wstype:
  1: 点对点
  2: 广播
msgtype:
  sysnotice / sysmail / usermsg
msgevent:
  login / logout / chatmsg / onlinelist
sender: 发送人
target: 接收人（target=all 表示广播给所有在线客户端）
msgdata: 消息内容
*/

// WsSendMsg 并发安全的消息投递入口：将消息放入 Hub 命令通道，由 Hub 统一分发至目标连接的有界发送队列。
func (c *PnChatCenter) WsSendMsg(msgtype, msgevent, sender, target string, msgData any) {
	select {
	case c.sendCh <- hubSendReq{
		msgType:  msgtype,
		msgEvent: msgevent,
		sender:   sender,
		target:   target,
		msgData:  msgData,
	}:
	case <-c.done:
	}
}

// WsGetOnlineList 返回当前在线客户端 key 列表快照，始终返回非 nil 切片。
func (c *PnChatCenter) WsGetOnlineList() map[string]any {
	c.clientsMu.RLock()
	onlinelist := make([]string, 0, len(c.clients))
	for _, cli := range c.clients {
		onlinelist = append(onlinelist, cli.Key)
	}
	c.clientsMu.RUnlock()
	slices.Sort(onlinelist)
	return map[string]any{
		"onlinelist": onlinelist,
	}
}

// Start 将 Hub 登记到指定任务管理器的常驻协程池中，保证进程优雅退出时自动收尾并等待连接关闭。
// 使用 stateMu + started 标记：首次调用若因 tasks 为空或注册失败返回错误，不消耗状态位，后续传入有效 tasks 仍可正常启动；
// 启动成功后重复调用为幂等空操作。
func (c *PnChatCenter) Start(tasks *pntask.Manager) error {
	if tasks == nil {
		tasks = core.GConfig.Tasks
	}
	if tasks == nil {
		return fmt.Errorf("任务管理器未初始化，无法启动 WebSocket Hub")
	}
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.started {
		return nil
	}
	if c.stopping {
		return fmt.Errorf("WebSocket Hub 已停止，无法再次启动")
	}
	if err := tasks.Go("ws-chat-hub", func(_ context.Context) error {
		c.runHub(tasks.Quit())
		return nil
	}); err != nil {
		return err
	}
	c.started = true
	return nil
}

// enterConn 在停机标记检查通过后登记一个活跃连接协程，保证不会与 pumpWG.Wait 并发。
func (c *PnChatCenter) enterConn() bool {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()
	if c.stopping {
		return false
	}
	c.pumpWG.Add(1)
	return true
}

// runHub 是唯一允许修改 c.clients、向 cli.Send 投递消息与调用 cli.closeSend 的协程。
// 绝不在本协程中执行任何网络读写，遇到慢消费者立即踢出并关闭其 Send 通道。
func (c *PnChatCenter) runHub(quit <-chan struct{}) {
	defer func() {
		// 停机收尾：先阻止新连接进入并关闭 done，再关闭所有在线客户端，最后等待所有读写协程退出
		c.stateMu.Lock()
		c.stopping = true
		c.stateMu.Unlock()
		close(c.done)
		c.closeAllClients()
		c.pumpWG.Wait()
	}()

	for {
		select {
		case <-quit:
			return

		case cli := <-c.register:
			c.regClient(cli)
			c.broadcastLoginNotice(cli)
			c.dispatchMsg("sysnotice", "onlinelist", "system", "all", c.WsGetOnlineList())

		case cli := <-c.unregister:
			if c.unregClient(cli) {
				c.dispatchMsg("sysnotice", "logout", "system", "all", wsLogoutNotice{
					UserSid: cli.Key,
					UserId:  cli.UserId,
					Roles:   cli.Roles,
				})
				c.dispatchMsg("sysnotice", "onlinelist", "system", "all", c.WsGetOnlineList())
			}

		case item := <-c.broadcast:
			c.handleClientFrame(item)

		case req := <-c.sendCh:
			c.dispatchMsg(req.msgType, req.msgEvent, req.sender, req.target, req.msgData)

		case userID := <-c.kickUserCh:
			c.kickByUserID(userID)

		case sKey := <-c.kickKeyCh:
			c.kickByKey(sKey)
		}
	}
}

// regClient 登记新连接；若存在同 Key 旧连接，先关闭旧连接发送队列使其平滑下线，不阻塞 Hub。
func (c *PnChatCenter) regClient(cli *client) {
	c.clientsMu.Lock()
	old := c.clients[cli.Key]
	c.clients[cli.Key] = cli
	c.clientsMu.Unlock()
	if old != nil && old != cli {
		old.closeSend()
	}
	log.Println("Reg:", cli.Key)
}

// unregClient 仅当在线表当前指向 cli 本身时才删除，避免重连后的旧连接延迟注销误删新连接。
func (c *PnChatCenter) unregClient(cli *client) bool {
	c.clientsMu.Lock()
	cur, ok := c.clients[cli.Key]
	removed := ok && cur == cli
	if removed {
		delete(c.clients, cli.Key)
	}
	c.clientsMu.Unlock()
	cli.closeSend()
	if removed {
		log.Println("UnReg:", cli.Key)
	}
	return removed
}

// evictSlowClient 在 runHub 协程内仅摘除在线表并关闭慢消费者 Send 通道，不递归发起广播；
// 若该连接确实是当前在线表中的有效连接，则入队 pendingKicks，交由外层 drainPendingKicks 统一迭代通知。
// 设计动机：若在此处直接调 dispatchMsg，内层广播踢出的其他慢消费者会提前 close(Send)，
// 导致外层快照循环推进到该客户端时在 select { case cli.Send <- payload: } 触发确定性 panic。
func (c *PnChatCenter) evictSlowClient(cli *client) {
	removed := false
	c.clientsMu.Lock()
	if cur, ok := c.clients[cli.Key]; ok && cur == cli {
		delete(c.clients, cli.Key)
		removed = true
	}
	c.clientsMu.Unlock()
	cli.closeSend()
	if removed {
		c.pendingKicks = append(c.pendingKicks, cli)
	}
}

// drainPendingKicks 以非递归迭代波次派发本轮广播期间被踢出慢消费者的 logout 通知与合并后的 onlinelist。
// 严格仅由 runHub 单协程调用；drainingKicks 防止内层 dispatchPlainMsg 再次触发重入。
// 每波次先全部发完该批 victims 的 logout，再统一只发一次 onlinelist，将级联开销从 O(K^2) 降为线性。
func (c *PnChatCenter) drainPendingKicks() {
	if c.drainingKicks || len(c.pendingKicks) == 0 {
		return
	}
	c.drainingKicks = true
	defer func() {
		c.drainingKicks = false
	}()

	for len(c.pendingKicks) > 0 {
		batch := c.pendingKicks
		c.pendingKicks = nil
		for _, cli := range batch {
			c.dispatchPlainMsg("sysnotice", "logout", "system", "all", wsLogoutNotice{
				UserSid: cli.Key,
				UserId:  cli.UserId,
				Roles:   cli.Roles,
			})
		}
		c.dispatchPlainMsg("sysnotice", "onlinelist", "system", "all", c.WsGetOnlineList())
	}
}

func (c *PnChatCenter) kickByKey(sKey string) {
	c.clientsMu.Lock()
	cli, ok := c.clients[sKey]
	if ok {
		delete(c.clients, sKey)
	}
	c.clientsMu.Unlock()
	if ok && cli != nil {
		cli.closeSend()
		c.dispatchMsg("sysnotice", "logout", "system", "all", wsLogoutNotice{
			UserSid: cli.Key,
			UserId:  cli.UserId,
			Roles:   cli.Roles,
		})
		c.dispatchMsg("sysnotice", "onlinelist", "system", "all", c.WsGetOnlineList())
	}
}

func (c *PnChatCenter) kickByUserID(userID string) {
	var victims []*client
	c.clientsMu.Lock()
	for k, cli := range c.clients {
		if cli.UserId == userID {
			delete(c.clients, k)
			victims = append(victims, cli)
		}
	}
	c.clientsMu.Unlock()
	for _, cli := range victims {
		cli.closeCode.Store(WsCloseSessionRevoked)
		cli.closeSend()
		c.dispatchMsg("sysnotice", "logout", "system", "all", wsLogoutNotice{
			UserSid: cli.Key,
			UserId:  cli.UserId,
			Roles:   cli.Roles,
		})
	}
	if len(victims) > 0 {
		c.dispatchMsg("sysnotice", "onlinelist", "system", "all", c.WsGetOnlineList())
	}
}

func (c *PnChatCenter) closeAllClients() {
	c.clientsMu.Lock()
	all := make([]*client, 0, len(c.clients))
	for k, cli := range c.clients {
		all = append(all, cli)
		delete(c.clients, k)
	}
	c.clientsMu.Unlock()
	for _, cli := range all {
		cli.closeSend()
		cli.closeConn()
	}
}

// enqueue 向单个客户端的非阻塞发送队列投递数据；队列满表明慢消费者积压，摘除并登记待通知队列以保护 Hub 与其余客户端。
// 调用契约：仅允许由 runHub 单协程调用；先检查 sendClosed 拦截同波次已被关闭的客户端，杜绝 send on closed channel。
func (c *PnChatCenter) enqueue(cli *client, payload []byte) {
	if cli == nil || cli.sendClosed.Load() {
		return
	}
	select {
	case cli.Send <- payload:
	default:
		log.Warnf("websocket 慢消费者队列已满，断开连接 key=%s", cli.Key)
		c.evictSlowClient(cli)
	}
}

func (c *PnChatCenter) snapshotClients() []*client {
	c.clientsMu.RLock()
	list := make([]*client, 0, len(c.clients))
	for _, cli := range c.clients {
		list = append(list, cli)
	}
	c.clientsMu.RUnlock()
	return list
}

// broadcastLoginNotice 广播新上线通知：最多预先序列化 2 份只读 JSON 载荷（self=true 与 self=false），
// 将原有 O(N) 次重复 JSON 序列化降至 O(1) 常数开销。
func (c *PnChatCenter) broadcastLoginNotice(joined *client) {
	clients := c.snapshotClients()
	if len(clients) == 0 {
		return
	}
	var selfPayload, otherPayload []byte
	marshalNotice := func(isSelf bool) ([]byte, error) {
		raw, err := util.ToJSON(wsOutboundMsg{
			MsgType:  "sysnotice",
			MsgEvent: "login",
			MsgData: wsLoginNotice{
				UserSid: joined.Key,
				UserId:  joined.UserId,
				Roles:   joined.Roles,
				Self:    isSelf,
			},
			Sender: "system",
			Target: "all",
		})
		if err != nil {
			return nil, err
		}
		return []byte(raw), nil
	}

	for _, cli := range clients {
		if cli.Key == joined.Key {
			if selfPayload == nil {
				var err error
				if selfPayload, err = marshalNotice(true); err != nil {
					log.Errorf("websocket 序列化登录通知失败: %v", err)
					continue
				}
			}
			c.enqueue(cli, selfPayload)
			continue
		}
		if otherPayload == nil {
			var err error
			if otherPayload, err = marshalNotice(false); err != nil {
				log.Errorf("websocket 序列化登录通知失败: %v", err)
				continue
			}
		}
		c.enqueue(cli, otherPayload)
	}
	c.drainPendingKicks()
}

// handleClientFrame 解析并校验客户端上行文本帧。
// 强类型解析杜绝类型断言 panic；强制使用服务端认证的 item.from.Key 作为 sender，
// 拒绝客户端伪造 sysnotice 或 login/logout/onlinelist 系统保留事件。
func (c *PnChatCenter) handleClientFrame(item wsBroadcastItem) {
	var msg wsInboundMsg
	if err := json.Unmarshal(item.raw, &msg); err != nil {
		log.Warnf("websocket 忽略非法 JSON 消息 key=%s: %v", item.from.Key, err)
		return
	}
	if msg.MsgType == "" || msg.MsgEvent == "" || msg.Target == "" || msg.MsgData == "" {
		log.Warnf("websocket 忽略缺少必填字段的消息 key=%s", item.from.Key)
		return
	}
	if msg.MsgType == "sysnotice" || msg.MsgEvent == "login" || msg.MsgEvent == "logout" || msg.MsgEvent == "onlinelist" {
		log.Warnf("websocket 拒绝客户端伪造系统事件 key=%s type=%s event=%s", item.from.Key, msg.MsgType, msg.MsgEvent)
		return
	}
	// 强制以已认证的客户端标识覆盖 sender，杜绝客户端冒充 system 或他人身份
	c.dispatchPlainMsg(msg.MsgType, msg.MsgEvent, item.from.Key, msg.Target, msg.MsgData)
}

func (c *PnChatCenter) dispatchMsg(msgtype, msgevent, sender, target string, msgData any) {
	if target == "all" && msgevent == "login" {
		// 兼容外部直接调 WsSendMsg("sysnotice", "login", ...) 且 msgData 为 map[string]any 的旧调用，
		// 仅克隆并序列化 self=true / self=false 至多 2 次，避免原地修改入参与 O(N) 重复编码。
		if srcMap, ok := msgData.(map[string]any); ok {
			if usersid, hasSid := srcMap["usersid"].(string); hasSid {
				var selfPayload, otherPayload []byte
				marshalCompat := func(isSelf bool) ([]byte, error) {
					cloned := maps.Clone(srcMap)
					cloned["self"] = isSelf
					raw, err := util.ToJSON(wsOutboundMsg{
						MsgType:  msgtype,
						MsgEvent: msgevent,
						MsgData:  cloned,
						Sender:   sender,
						Target:   target,
					})
					if err != nil {
						return nil, err
					}
					return []byte(raw), nil
				}
				for _, cli := range c.snapshotClients() {
					if cli.Key == usersid {
						if selfPayload == nil {
							var err error
							if selfPayload, err = marshalCompat(true); err != nil {
								log.Errorf("websocket 序列化消息失败: %v", err)
								continue
							}
						}
						c.enqueue(cli, selfPayload)
						continue
					}
					if otherPayload == nil {
						var err error
						if otherPayload, err = marshalCompat(false); err != nil {
							log.Errorf("websocket 序列化消息失败: %v", err)
							continue
						}
					}
					c.enqueue(cli, otherPayload)
				}
				c.drainPendingKicks()
				return
			}
		}
	}
	c.dispatchPlainMsg(msgtype, msgevent, sender, target, msgData)
}

func (c *PnChatCenter) dispatchPlainMsg(msgtype, msgevent, sender, target string, msgData any) {
	payloadStr, err := util.ToJSON(wsOutboundMsg{
		MsgType:  msgtype,
		MsgEvent: msgevent,
		MsgData:  msgData,
		Sender:   sender,
		Target:   target,
	})
	if err != nil {
		log.Errorf("websocket 序列化消息失败: %v", err)
		return
	}
	payload := []byte(payloadStr)

	if target == "all" {
		for _, cli := range c.snapshotClients() {
			c.enqueue(cli, payload)
		}
		c.drainPendingKicks()
		return
	}

	c.clientsMu.RLock()
	targetCli := c.clients[target]
	senderCli := c.clients[sender]
	c.clientsMu.RUnlock()

	if targetCli == nil {
		return
	}
	c.enqueue(targetCli, payload)
	// 给发送人回推一份（若发送人与接收人相同则只发一次）
	if senderCli != nil && senderCli != targetCli {
		c.enqueue(senderCli, payload)
	}
	c.drainPendingKicks()
}
