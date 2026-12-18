// 文件职责（client.go）：单条 WebSocket 客户端连接的生命周期结构与读写泵（readPump / writePump / serveConn），
// 严格执行单读单写协程契约、64KB 读上限、Pong 超时回收与 4001/1001 优雅关闭帧语义。
package PnWebSocket

import (
	"bytes"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/models"

	"github.com/gofiber/contrib/v3/websocket"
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
