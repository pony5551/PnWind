// Package PnWebSocket 提供基于 Fiber WebSocket 的实时消息中心（/ws）。
//
// 并发与生命周期约定：
//   - 单一 Hub 协程（由 pntask.Manager.Go 托管）独占管理所有在线连接表写入、广播分发与慢消费者踢出，
//     Hub 内只做内存操作与非阻塞投递，严禁执行任何网络 I/O，彻底杜绝队头阻塞。
//   - 每条客户端连接由 1 个 readPump + 1 个 writePump 协程组成：readPump 独占读操作并设置读上限与 Pong 超时，
//     writePump 独占写操作并定时发送 Ping 与带超时的写帧，满足底层 websocket.Conn 单读单写并发契约。
//   - 进程优雅退出时，Tasks.Stop() 关闭 Quit 通道，Hub 停止接收新连接、关闭所有在线客户端发送通道并等待
//     全部读写协程收尾完毕后返回，确保被 Fiber Hijack 的 WebSocket 连接无协程/句柄泄漏。
package PnWebSocket

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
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

// client 表示一条已通过鉴权的 WebSocket 连接。
// Send 通道仅允许由 Hub 协程写入与关闭（via closeSend），writePump 仅消费该通道。
// sendClosed 标记 Send 通道是否已被 Hub 关闭，用于在同轮快照遍历及延迟踢出队列中
// 彻底杜绝向已关闭 Send 通道投递引发的 `panic: send on closed channel`。
type client struct {
	Key    string
	UserId string
	Roles  []string
	Conn   *websocket.Conn
	Send   chan []byte

	sendCloseOnce sync.Once
	connCloseOnce sync.Once
	closedOnce    sync.Once
	sendClosed    atomic.Bool
	connClosed    atomic.Bool
	closeCode     atomic.Int32 // 0 使用 CloseGoingAway(1001)；WsCloseSessionRevoked(4001) 表示主动吊销会话
	closed        chan struct{}
}

func newClient(sKey, userID string, roles []string, conn *websocket.Conn, bufSize int) *client {
	if bufSize <= 0 {
		bufSize = wsSendBufferSize
	}
	return &client{
		Key:    sKey,
		UserId: userID,
		Roles:  slices.Clone(roles),
		Conn:   conn,
		Send:   make(chan []byte, bufSize),
		closed: make(chan struct{}),
	}
}

// signalClosed 幂等关闭 cli.closed 通知通道，允许任意协程安全唤醒 readPump 与 writePump 立即退出，
// 同时不破坏“仅 Hub 协程可关闭 cli.Send”的并发契约。
func (cli *client) signalClosed() {
	cli.closedOnce.Do(func() {
		close(cli.closed)
	})
}

// closeFrame 按客户端关闭原因构造标准 WebSocket Close 控制帧载荷。
func (cli *client) closeFrame() []byte {
	if cli.closeCode.Load() == WsCloseSessionRevoked {
		return websocket.FormatCloseMessage(WsCloseSessionRevoked, "session_revoked")
	}
	return websocket.FormatCloseMessage(websocket.CloseGoingAway, "")
}

// closeSend 关闭客户端的发送队列与关闭信号，仅允许由 Hub 协程调用。
// 必须在 close(cli.Send) 之前原子置位 sendClosed，确保同一协程内后续快照迭代或队列清理
// 在任何 select 投递前都能识别该连接已关闭，杜绝 send on closed channel panic。
func (cli *client) closeSend() {
	cli.sendCloseOnce.Do(func() {
		cli.sendClosed.Store(true)
		cli.signalClosed()
		close(cli.Send)
	})
}

// closeConn 幂等关闭底层网络连接并触发 cli.closed，立即打断阻塞的 ReadMessage 与 writePump 等待，
// 防止 UnReg 回退路径或异常断开后写协程滞留至下一轮 pingPeriod。
func (cli *client) closeConn() {
	cli.connCloseOnce.Do(func() {
		cli.connClosed.Store(true)
		cli.signalClosed()
		if cli.Conn != nil {
			_ = cli.Conn.Close()
		}
	})
}

// wsInboundMsg 客户端上行消息的强类型定义，彻底消除 map[string]any 裸类型断言 panic。
type wsInboundMsg struct {
	MsgType  string `json:"msgtype"`
	MsgEvent string `json:"msgevent"`
	Sender   string `json:"sender"`
	Target   string `json:"target"`
	MsgData  string `json:"msgdata"`
}

// wsOutboundMsg 服务端下发给客户端的标准消息信封，保持与既有协议 JSON 字段完全一致。
type wsOutboundMsg struct {
	MsgType  string `json:"msgtype"`
	MsgEvent string `json:"msgevent"`
	MsgData  any    `json:"msgdata"`
	Sender   string `json:"sender"`
	Target   string `json:"target"`
}

// wsLoginNotice 系统登录通知负载；保留 self 字段确保前端协议兼容。
type wsLoginNotice struct {
	UserSid string   `json:"usersid"`
	UserId  string   `json:"UserId"`
	Roles   []string `json:"Roles"`
	Self    bool     `json:"self"`
}

// wsLogoutNotice 系统登出通知负载。
type wsLogoutNotice struct {
	UserSid string   `json:"usersid"`
	UserId  string   `json:"UserId"`
	Roles   []string `json:"Roles"`
}

type wsBroadcastItem struct {
	from *client
	raw  []byte
}

type hubSendReq struct {
	msgType  string
	msgEvent string
	sender   string
	target   string
	msgData  any
}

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

func (c *PnChatCenter) broadcastLoginNotice(joined *client) {
	for _, cli := range c.snapshotClients() {
		payload, err := util.ToJSON(wsOutboundMsg{
			MsgType:  "sysnotice",
			MsgEvent: "login",
			MsgData: wsLoginNotice{
				UserSid: joined.Key,
				UserId:  joined.UserId,
				Roles:   joined.Roles,
				Self:    cli.Key == joined.Key,
			},
			Sender: "system",
			Target: "all",
		})
		if err != nil {
			log.Errorf("websocket 序列化登录通知失败: %v", err)
			continue
		}
		c.enqueue(cli, []byte(payload))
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
	if target == "all" {
		// 兼容外部直接调 WsSendMsg("sysnotice", "login", ...) 且 msgData 为 map[string]any 的旧调用，
		// 每接收者克隆一份 map，避免原地修改入参或对非 map 值做危险断言。
		if msgevent == "login" {
			if srcMap, ok := msgData.(map[string]any); ok {
				usersid, hasSid := srcMap["usersid"].(string)
				if hasSid {
					for _, cli := range c.snapshotClients() {
						cloned := maps.Clone(srcMap)
						cloned["self"] = cli.Key == usersid
						payload, err := util.ToJSON(wsOutboundMsg{
							MsgType:  msgtype,
							MsgEvent: msgevent,
							MsgData:  cloned,
							Sender:   sender,
							Target:   target,
						})
						if err != nil {
							log.Errorf("websocket 序列化消息失败: %v", err)
							continue
						}
						c.enqueue(cli, []byte(payload))
					}
					c.drainPendingKicks()
					return
				}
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

func (c *PnChatCenter) serveConn(con *websocket.Conn) {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("websocket 连接处理异常恢复: %v", r)
		}
	}()

	tokenList, ok := con.Locals("tokenList").(models.SysTokenList)
	if !ok {
		_ = con.Close()
		return
	}
	if !c.enterConn() {
		_ = con.Close()
		return
	}
	defer c.pumpWG.Done()

	// 使用 ":" 分隔 UserId 与纯数字 tokenList.Id，彻底杜绝 ("u1", 23) 与 ("u12", 3) 拼接成同串引发跨用户踢线。
	sKey := fmt.Sprintf("%s:%d", tokenList.UserId, tokenList.Id)
	cli := newClient(sKey, tokenList.UserId, tokenList.Roles, con, c.sendBufSize)

	// 无缓冲 register：成功投递即代表 Hub 已完成接管，之后必由 Hub 负责关闭 cli.Send
	select {
	case c.register <- cli:
	case <-c.done:
		cli.closeConn()
		return
	}

	var writeWG sync.WaitGroup
	writeWG.Add(1)
	go func() {
		defer writeWG.Done()
		defer func() {
			if r := recover(); r != nil {
				log.Errorf("websocket 写协程异常恢复 key=%s: %v", cli.Key, r)
				cli.closeConn()
			}
		}()
		c.writePump(cli)
	}()

	defer func() {
		select {
		case c.unregister <- cli:
		case <-c.done:
		}
		cli.closeConn()
		writeWG.Wait()
	}()

	c.readPump(cli)
}

func (c *PnChatCenter) readPump(cli *client) {
	cli.Conn.SetReadLimit(c.readLimit)
	_ = cli.Conn.SetReadDeadline(time.Now().Add(c.pongWait))
	cli.Conn.SetPongHandler(func(string) error {
		return cli.Conn.SetReadDeadline(time.Now().Add(c.pongWait))
	})

	for {
		messageType, message, err := cli.Conn.ReadMessage()
		if err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseNormalClosure, websocket.CloseAbnormalClosure) {
				log.Warnf("websocket 读取异常 key=%s: %v", cli.Key, err)
			}
			return
		}
		if messageType == websocket.TextMessage {
			select {
			case c.broadcast <- wsBroadcastItem{from: cli, raw: bytes.Clone(message)}:
			case <-c.done:
				return
			case <-cli.closed:
				return
			}
		} else {
			log.Printf("websocket 忽略非文本帧 key=%s type=%d", cli.Key, messageType)
		}
	}
}

func (c *PnChatCenter) writePump(cli *client) {
	ticker := time.NewTicker(c.pingPeriod)
	defer ticker.Stop()

	for {
		select {
		case msg, ok := <-cli.Send:
			if !ok {
				// 发送队列已关闭：使用短超时尝试通知对端优雅断开，随即关闭底层连接
				closeWait := min(c.writeWait, time.Second)
				_ = cli.Conn.SetWriteDeadline(time.Now().Add(closeWait))
				_ = cli.Conn.WriteMessage(websocket.CloseMessage, cli.closeFrame())
				cli.closeConn()
				return
			}
			_ = cli.Conn.SetWriteDeadline(time.Now().Add(c.writeWait))
			if err := cli.Conn.WriteMessage(websocket.TextMessage, msg); err != nil {
				log.Warnf("websocket 写入失败 key=%s: %v", cli.Key, err)
				cli.closeConn()
				return
			}

		case <-cli.closed:
			// 连接已被 Hub 或 UnReg 回退路径标记关闭：若底层连接尚未关闭则尝试发送优雅断开帧，随后立即退出写协程
			if !cli.connClosed.Load() && cli.Conn != nil {
				closeWait := min(c.writeWait, time.Second)
				_ = cli.Conn.SetWriteDeadline(time.Now().Add(closeWait))
				_ = cli.Conn.WriteMessage(websocket.CloseMessage, cli.closeFrame())
			}
			cli.closeConn()
			return

		case <-ticker.C:
			_ = cli.Conn.SetWriteDeadline(time.Now().Add(c.writeWait))
			if err := cli.Conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				cli.closeConn()
				return
			}
		}
	}
}

// isLoopbackHostPort 判断 host 或 host:port 的主机部分是否为本机环回地址（localhost / 127.0.0.0/8 / ::1）。
func isLoopbackHostPort(hostport string) bool {
	h := strings.TrimSpace(hostport)
	if h == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	} else {
		h = strings.Trim(h, "[]")
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// checkWSOrigin 校验浏览器 WebSocket 握手的 Origin 头，防止跨站 WebSocket 劫持（CSWSH）：
//   - 无 Origin 头（原生/命令行客户端）放行；
//   - 同源请求（Origin 的 host 与请求 Host 一致，忽略大小写）始终放行；
//   - Origin 与 Host 同为本机环回地址时放行（兼容本地前端开发代理如 localhost:8848 -> 127.0.0.1:9001，同时仍拦截外站跨源请求本机服务）；
//   - 其余跨源请求仅在精确命中 AllowedOrigins 白名单时放行（不接受 "*" 通配）。
func (c *PnChatCenter) checkWSOrigin(ctx fiber.Ctx) bool {
	origin := strings.TrimSpace(ctx.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	reqHost := ctx.Host()
	if strings.EqualFold(u.Host, reqHost) {
		return true
	}
	if isLoopbackHostPort(u.Host) && isLoopbackHostPort(reqHost) {
		return true
	}
	for _, allowed := range c.AllowedOrigins {
		if allowed != "*" && strings.EqualFold(strings.TrimSpace(allowed), origin) {
			return true
		}
	}
	return false
}

// UseWebSocket 精确挂载 GET /ws 鉴权中间件与升级路由（不再使用宽泛的 app.Use("/ws") 误拦截 /ws/*），
// 并将 Hub 注册进全局任务管理器与全局会话踢出钩子。
func (c *PnChatCenter) UseWebSocket(app *fiber.App) {
	globalCenter.Store(c)
	utils.SetKickUsersHook(KickGlobalUsers)

	wsAuth := func(ctx fiber.Ctx) error {
		if !c.checkWSOrigin(ctx) {
			log.Warnf("websocket 拒绝非允许来源 Origin=%q Host=%q ip=%s", ctx.Get("Origin"), ctx.Host(), ctx.IP())
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"code":    utils.Resp_code_authFail30002,
				"message": "非法的 WebSocket 来源",
			})
		}

		// 优先支持标准 Authorization: Bearer / Access-Token，同时兼容浏览器子协议 Sec-Websocket-Protocol。
		// 注意：middleware.TokenFromRequest 在 WebSocket 升级请求下也会读取 Sec-Websocket-Protocol，
		// 因此需显式判断请求头是否自带 Authorization / Access-Token，以准确决定握手响应是否回显子协议名（RFC 6455）。
		subProtoToken := strings.Clone(ctx.Get(SecWebsocketProtocol))
		hasHeaderToken := strings.TrimPrefix(ctx.Get(fiber.HeaderAuthorization), "Bearer ") != "" || ctx.Get("Access-Token") != ""
		accessToken := middleware.TokenFromRequest(ctx)
		usedSubProto := !hasHeaderToken && subProtoToken != ""
		if accessToken == "" && subProtoToken != "" {
			accessToken = subProtoToken
			usedSubProto = true
		}

		payload, err := middleware.ParseJWT(accessToken, false)
		if err != nil {
			pageResp := fiber.Map{
				"code":    utils.Resp_code_loginFail10010,
				"message": utils.RespCodeEnum(utils.Resp_code_loginFail10010).CodeParse(),
			}
			return ctx.Status(fiber.StatusUnauthorized).JSON(pageResp)
		}

		// 读取 tokenlist，使用带超时的请求上下文
		db, err := core.GConfig.GetMainDB()
		if err != nil {
			return err
		}
		dbCtx, cancel := context.WithTimeout(ctx.Context(), wsDBTimeout)
		defer cancel()

		tokenList := models.SysTokenList{}
		err = db.GetContext(dbCtx, &tokenList, "select * from db_sys_tokenlist where token_id=$1", payload.ID)
		if err != nil {
			pageResp := fiber.Map{
				"code":    utils.Resp_code_loginFail10009,
				"message": utils.RespCodeEnum(utils.Resp_code_loginFail10009).CodeParse(),
			}
			return ctx.Status(fiber.StatusUnauthorized).JSON(pageResp)
		}
		// 管理员通道（/ws）仅限管理员（user_type=1）接入，普通用户（user_type=2）一律拒绝
		if tokenList.UserType != models.UserTypeAdmin {
			pageResp := fiber.Map{
				"code":    utils.Resp_code_authFail30002,
				"message": utils.RespCodeEnum(utils.Resp_code_authFail30002).CodeParse(),
			}
			return ctx.Status(fiber.StatusForbidden).JSON(pageResp)
		}

		// 更新 tokenList；Ip 显式深拷贝，避免 websocket.Conn.capture 浅拷贝结构体后与 fasthttp 缓冲区产生悬垂引用
		now := time.Now()
		tokenList.UpdatedAt = now
		tokenList.Ip = strings.Clone(ctx.IP()) // 只记地址，不带端口；和鉴权中间件是同一个取法
		_, err = db.ExecContext(dbCtx, "update db_sys_tokenlist set updated_at=$1,ip=$2 where token_id=$3", now, tokenList.Ip, payload.ID)
		if err != nil {
			pageResp := fiber.Map{
				"code":    utils.Resp_code_loginFail10009,
				"message": utils.RespCodeEnum(utils.Resp_code_loginFail10009).CodeParse(),
			}
			return ctx.Status(fiber.StatusUnauthorized).JSON(pageResp)
		}

		// ws 不需要页面权限判断
		tokenList.UserMenuSet = []string{}

		if websocket.IsWebSocketUpgrade(ctx) {
			// 仅当客户端经由 Sec-Websocket-Protocol 传递时才按 RFC 6455 回显协议名；Bearer 方式不向响应头回显令牌
			if usedSubProto {
				ctx.Response().Header.Set(SecWebsocketProtocol, subProtoToken)
			}
			ctx.Locals("allowed", true)
			ctx.Locals("tokenList", tokenList)
			return ctx.Next()
		}

		return ctx.SendStatus(fiber.StatusUpgradeRequired)
	}

	if err := c.Start(core.GConfig.Tasks); err != nil {
		log.Errorf("启动 WebSocket Hub 失败: %v", err)
	}

	app.Get("/ws", wsAuth, websocket.New(func(con *websocket.Conn) {
		c.serveConn(con)
	}))
}
