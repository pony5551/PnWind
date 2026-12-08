package pnamqp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"

	amqp "github.com/rabbitmq/amqp091-go"
)

// buildAMQPURL 构造经过 URL 转义的 AMQP 连接串，同时返回不含口令的脱敏日志地址。
func buildAMQPURL(mqConfig MQConfig) (rawURL, safeLogURL string) {
	scheme := "amqp"
	if mqConfig.TLS {
		scheme = "amqps"
	}
	u := url.URL{
		Scheme: scheme,
		User:   url.UserPassword(mqConfig.User, mqConfig.Pass),
		Host:   mqConfig.Server,
		Path:   "/" + strings.TrimPrefix(mqConfig.Vhost, "/"),
	}
	return u.String(), u.Redacted()
}

// PnMQClient 并发安全的 RabbitMQ 客户端：
//   - m 保护 Connection / Channel / notifyConnClose / notifyChanClose / closed 的全部读写；
//   - pushMu 串行化单 Channel 上的发布确认，避免并发 Push 争抢确认帧；
//   - closeOnce 与 ctx/cancel/wg 保证 Close() 幂等、断连状态也可立刻终止重连协程且无泄漏。
type PnMQClient struct {
	Tag             string
	m               *sync.RWMutex
	pushMu          sync.Mutex
	QueueName       string
	Exchange        string
	ExchangeType    string
	RoutingKey      string
	Connection      *amqp.Connection
	Channel         *amqp.Channel
	Done            chan bool
	notifyConnClose chan *amqp.Error
	notifyChanClose chan *amqp.Error
	isReady         int32
	closed          bool
	closeOnce       sync.Once
	ctx             context.Context
	cancel          context.CancelFunc
	wg              sync.WaitGroup

	// 重试计数控制（全部由 retryMutex 保护）
	retryCount    int32
	lastRetryTime time.Time
	retryMutex    sync.Mutex
}

const (
	reconnectDelay     = 10 * time.Second
	reInitDelay        = 5 * time.Second
	resendDelay        = 5 * time.Second
	pushTimeout        = 10 * time.Second
	dialTimeout        = 10 * time.Second
	maxRetries         = 3
	retryResetInterval = 60 * time.Second
)

var (
	errNotConnected  = errors.New("not connected to a server")
	errAlreadyClosed = errors.New("already closed: not connected to the server")
	errShutdown      = errors.New("client is shutting down")
)

// NewPnMQClient 创建客户端并在后台启动带 recover 与优雅退出的自动重连协程。
func NewPnMQClient(tag string, addr, queueName, exchangeName, exchangeType, routingKey string) *PnMQClient {
	ctx, cancel := context.WithCancel(context.Background())
	client := &PnMQClient{
		Tag:           tag,
		m:             &sync.RWMutex{},
		QueueName:     queueName,
		Exchange:      exchangeName,
		ExchangeType:  exchangeType,
		RoutingKey:    routingKey,
		Done:          make(chan bool),
		ctx:           ctx,
		cancel:        cancel,
		lastRetryTime: time.Now(),
	}
	client.wg.Add(1)
	go client.handleReconnect(addr)
	return client
}

func (client *PnMQClient) GetIsReady() bool {
	return atomic.LoadInt32(&client.isReady) == 1
}

func (client *PnMQClient) setReady(ready bool) {
	if ready {
		atomic.StoreInt32(&client.isReady, 1)
	} else {
		atomic.StoreInt32(&client.isReady, 0)
	}
}

func (client *PnMQClient) isClosed() bool {
	client.m.RLock()
	defer client.m.RUnlock()
	return client.closed
}

// sleepWithDone 等待 d 或提前响应 client.Done 关闭，使用可停止的 Timer 避免循环内泄漏。
func (client *PnMQClient) sleepWithDone(d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-client.Done:
		return false
	case <-timer.C:
		return true
	}
}

// shouldRetry 重试限频控制，所有字段均在 retryMutex 保护下读写。
func (client *PnMQClient) shouldRetry() bool {
	client.retryMutex.Lock()
	defer client.retryMutex.Unlock()

	now := time.Now()
	if now.Sub(client.lastRetryTime) > retryResetInterval {
		client.retryCount = 0
		client.lastRetryTime = now
	}

	if client.retryCount >= maxRetries {
		log.Warnf("Max retries (%d) reached, waiting for reset interval", maxRetries)
		return false
	}

	client.retryCount++
	return true
}

func (client *PnMQClient) resetRetry() {
	client.retryMutex.Lock()
	client.retryCount = 0
	client.lastRetryTime = time.Now()
	client.retryMutex.Unlock()
}

// handleReconnect 后台自动重连循环，退出时释放 wg，并内置 recover 防止异常终止进程。
func (client *PnMQClient) handleReconnect(addr string) {
	defer client.wg.Done()
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("PnMQClient[%s] handleReconnect panic: %v\n%s", client.Tag, r, debug.Stack())
		}
	}()

	for {
		select {
		case <-client.Done:
			return
		default:
		}

		client.setReady(false)

		if !client.shouldRetry() {
			if !client.sleepWithDone(retryResetInterval) {
				return
			}
			continue
		}

		log.Infof("[%s] attempting to connect", client.Tag)
		conn, err := client.connect(addr)
		if err != nil {
			if client.isClosed() {
				return
			}
			log.Errorf("failed to connect. Retrying in %v: %v", reconnectDelay, err)
			if !client.sleepWithDone(reconnectDelay) {
				return
			}
			continue
		}

		log.Infof("[%s] connected successfully", client.Tag)
		client.resetRetry()

		if done := client.handleReInit(conn); done {
			return
		}
	}
}

// connect 使用绑定 client.ctx 的 Dialer 建连，并设置与 amqp.DefaultDial 一致的握手超时 deadline，
// 避免 TCP 已建连但 TLS/AMQP 握手卡死时阻塞 Close() 的 wg.Wait()。
func (client *PnMQClient) connect(addr string) (*amqp.Connection, error) {
	dialer := &net.Dialer{Timeout: dialTimeout}
	config := amqp.Config{
		Heartbeat: 10 * time.Second,
		Locale:    "en_US",
		Dial: func(network, target string) (net.Conn, error) {
			conn, err := dialer.DialContext(client.ctx, network, target)
			if err != nil {
				return nil, err
			}
			if err := conn.SetDeadline(time.Now().Add(dialTimeout)); err != nil {
				_ = conn.Close()
				return nil, err
			}
			return conn, nil
		},
	}

	conn, err := amqp.DialConfig(addr, config)
	if err != nil {
		return nil, err
	}

	if err := client.changeConnection(conn); err != nil {
		_ = conn.Close()
		return nil, err
	}
	return conn, nil
}

// handleReInit 通道初始化与断线监听循环；每次进入 select 前均持读锁取通知通道快照。
func (client *PnMQClient) handleReInit(conn *amqp.Connection) bool {
	for {
		select {
		case <-client.Done:
			return true
		default:
		}

		client.setReady(false)

		err := client.init(conn)
		if err != nil {
			if client.isClosed() {
				return true
			}
			log.Errorf("failed to initialize channel, retrying in %v: %v", reInitDelay, err)
			connCloseCh := client.getNotifyConnClose()
			timer := time.NewTimer(reInitDelay)
			select {
			case <-client.Done:
				timer.Stop()
				return true
			case closeErr := <-connCloseCh:
				timer.Stop()
				log.Infof("[%s] connection closed (%v), reconnecting...", client.Tag, closeErr)
				return false
			case <-timer.C:
			}
			timer.Stop()
			continue
		}

		connCloseCh, chanCloseCh := client.getNotifyChans()
		select {
		case <-client.Done:
			return true
		case closeErr := <-connCloseCh:
			log.Infof("[%s] connection closed (%v), reconnecting...", client.Tag, closeErr)
			return false
		case closeErr := <-chanCloseCh:
			log.Infof("[%s] channel closed (%v), re-running init...", client.Tag, closeErr)
		}
	}
}

func (client *PnMQClient) getNotifyConnClose() <-chan *amqp.Error {
	client.m.RLock()
	defer client.m.RUnlock()
	return client.notifyConnClose
}

func (client *PnMQClient) getNotifyChans() (<-chan *amqp.Error, <-chan *amqp.Error) {
	client.m.RLock()
	defer client.m.RUnlock()
	return client.notifyConnClose, client.notifyChanClose
}

// init 初始化 Channel、确认模式、QoS 与队列/交换机声明。
func (client *PnMQClient) init(conn *amqp.Connection) error {
	ch, err := conn.Channel()
	if err != nil {
		return err
	}

	if err = ch.Confirm(false); err != nil {
		_ = ch.Close()
		return err
	}

	if err = ch.Qos(1, 0, false); err != nil {
		_ = ch.Close()
		return err
	}

	if client.Exchange != "" {
		if err = ch.ExchangeDeclare(
			client.Exchange,
			client.ExchangeType,
			true,  // durable
			false, // auto-deleted
			false, // internal
			false, // no-wait
			nil,   // arguments
		); err != nil {
			_ = ch.Close()
			return err
		}

		if _, err = ch.QueueDeclare(
			client.QueueName,
			true,  // Durable
			false, // Delete when unused
			false, // Exclusive
			false, // No-wait
			nil,   // Arguments
		); err != nil {
			_ = ch.Close()
			return err
		}

		if err = ch.QueueBind(
			client.QueueName,
			client.RoutingKey,
			client.Exchange,
			false,
			nil,
		); err != nil {
			_ = ch.Close()
			return err
		}
	} else {
		if _, err = ch.QueueDeclare(
			client.QueueName,
			true,  // Durable
			false, // Delete when unused
			false, // Exclusive
			false, // No-wait
			nil,   // Arguments
		); err != nil {
			_ = ch.Close()
			return err
		}
	}

	if err := client.changeChannel(ch); err != nil {
		_ = ch.Close()
		return err
	}
	client.setReady(true)
	log.Infof("[%s] client init done", client.Tag)
	return nil
}

// changeConnection 在写锁下更新 Connection；若客户端已关闭则返回 errShutdown 由调用方立即关闭连接。
func (client *PnMQClient) changeConnection(connection *amqp.Connection) error {
	client.m.Lock()
	defer client.m.Unlock()
	if client.closed {
		return errShutdown
	}
	client.Connection = connection
	client.notifyConnClose = make(chan *amqp.Error, 1)
	client.Connection.NotifyClose(client.notifyConnClose)
	return nil
}

// changeChannel 在写锁下更新 Channel；若客户端已关闭则返回 errShutdown。
func (client *PnMQClient) changeChannel(channel *amqp.Channel) error {
	client.m.Lock()
	defer client.m.Unlock()
	if client.closed {
		return errShutdown
	}
	client.Channel = channel
	client.notifyChanClose = make(chan *amqp.Error, 1)
	client.Channel.NotifyClose(client.notifyChanClose)
	return nil
}

// maxPushAttempts 限制 Push 单次调用的最大尝试次数（含首次发送），避免 broker 长期不可用时无限阻塞调用方（MCH-05）。
const maxPushAttempts = 5

// Push 可靠推送消息并等待该消息专属的 Publisher Confirmation。
// 内部仅在单次发布与等待确认期间持有 pushMu（串行化单 Channel 上的发布确认，杜绝并发帧交错），
// 在退避等待期间主动释放 pushMu 并限制最多重试 maxPushAttempts 次，避免全站调用方长期死等（修复 MCH-05）。
func (client *PnMQClient) Push(data []byte) error {
	if !client.GetIsReady() {
		return errNotConnected
	}

	ticker := time.NewTicker(resendDelay)
	defer ticker.Stop()

	var lastErr error
	for attempt := 0; attempt < maxPushAttempts; attempt++ {
		select {
		case <-client.Done:
			return errShutdown
		default:
		}

		confirm, acked, waitErr, pubErr := client.pushOnceWithConfirm(data)
		if pubErr != nil {
			lastErr = pubErr
			log.Errorf("push failed (%d/%d). Retrying: %v", attempt+1, maxPushAttempts, pubErr)
		} else if waitErr != nil {
			if client.isClosed() {
				return errShutdown
			}
			log.Warnf("push confirmation failed: %v", waitErr)
			return fmt.Errorf("push confirmation timeout: %w", waitErr)
		} else if acked {
			log.Debugf("push confirmed [%d]", confirm.DeliveryTag)
			return nil
		} else {
			lastErr = fmt.Errorf("push not acknowledged [%d]", confirm.DeliveryTag)
			log.Warnf("push not acknowledged [%d] (%d/%d)", confirm.DeliveryTag, attempt+1, maxPushAttempts)
		}

		if attempt+1 >= maxPushAttempts {
			break
		}
		select {
		case <-client.Done:
			return errShutdown
		case <-ticker.C:
		}
	}
	if lastErr == nil {
		lastErr = errNotConnected
	}
	return lastErr
}

// pushOnceWithConfirm 在 pushMu 保护下执行单次带确认的发布并等待确认返回，确保不持锁退避睡眠。
func (client *PnMQClient) pushOnceWithConfirm(data []byte) (confirm *amqp.DeferredConfirmation, acked bool, waitErr, pubErr error) {
	client.pushMu.Lock()
	defer client.pushMu.Unlock()

	confirm, pubErr = client.publishWithConfirm(data)
	if pubErr != nil {
		return nil, false, nil, pubErr
	}
	waitCtx, cancel := context.WithTimeout(client.ctx, pushTimeout)
	defer cancel()
	acked, waitErr = confirm.WaitContext(waitCtx)
	return confirm, acked, waitErr, nil
}

func (client *PnMQClient) publishWithConfirm(data []byte) (*amqp.DeferredConfirmation, error) {
	if !client.GetIsReady() {
		return nil, errNotConnected
	}

	client.m.RLock()
	channel := client.Channel
	client.m.RUnlock()

	if channel == nil {
		return nil, errNotConnected
	}

	ctx, cancel := context.WithTimeout(client.ctx, pushTimeout)
	defer cancel()

	exchange, routingKey := "", client.QueueName
	if client.Exchange != "" {
		exchange, routingKey = client.Exchange, client.RoutingKey
	}

	return channel.PublishWithDeferredConfirmWithContext(
		ctx,
		exchange,
		routingKey,
		false, // Mandatory
		false, // Immediate
		amqp.Publishing{
			ContentType:     "text/plain",
			Body:            data,
			ContentEncoding: "utf-8",
			Timestamp:       time.Now(),
			DeliveryMode:    amqp.Persistent,
		},
	)
}

// UnsafePush 不等待确认直接发布消息，保留原有导出签名。
// 与 Push 共用 pushMu 串行化底层 amqp.Channel.PublishWithContext 写帧，防止并发写同一非线程安全 Channel 引发帧错乱（MCH-05）。
func (client *PnMQClient) UnsafePush(data []byte) error {
	if !client.GetIsReady() {
		return errNotConnected
	}

	client.pushMu.Lock()
	defer client.pushMu.Unlock()

	client.m.RLock()
	channel := client.Channel
	client.m.RUnlock()

	if channel == nil {
		return errNotConnected
	}

	ctx, cancel := context.WithTimeout(client.ctx, pushTimeout)
	defer cancel()

	exchange, routingKey := "", client.QueueName
	if client.Exchange != "" {
		exchange, routingKey = client.Exchange, client.RoutingKey
	}

	return channel.PublishWithContext(
		ctx,
		exchange,
		routingKey,
		false, // Mandatory
		false, // Immediate
		amqp.Publishing{
			ContentType:     "text/plain",
			Body:            data,
			ContentEncoding: "utf-8",
			Timestamp:       time.Now(),
			DeliveryMode:    amqp.Persistent,
		},
	)
}

// Consume 获取消息消费通道。
func (client *PnMQClient) Consume() (<-chan amqp.Delivery, error) {
	if !client.GetIsReady() {
		return nil, errNotConnected
	}

	client.m.RLock()
	channel := client.Channel
	client.m.RUnlock()

	if channel == nil {
		return nil, errNotConnected
	}

	return channel.Consume(
		client.QueueName,
		"",    // Consumer
		false, // Auto-Ack
		false, // Exclusive
		false, // No-local
		false, // No-Wait
		nil,   // Args
	)
}

// Close 幂等、并发安全地关闭客户端并等待后台重连协程完全退出。
// 即使当前处于未连接/重连状态也能立即取消拨号、停止协程，不会泄漏。
func (client *PnMQClient) Close() error {
	var (
		err    error
		closed bool
	)
	client.closeOnce.Do(func() {
		closed = true
		client.m.Lock()
		client.closed = true
		ch := client.Channel
		conn := client.Connection
		client.Channel = nil
		client.Connection = nil
		client.m.Unlock()

		client.setReady(false)
		client.cancel()
		close(client.Done)

		if ch != nil {
			if e := ch.Close(); e != nil && !errors.Is(e, amqp.ErrClosed) {
				err = e
			}
		}
		if conn != nil {
			if e := conn.Close(); e != nil && !errors.Is(e, amqp.ErrClosed) && err == nil {
				err = e
			}
		}
	})
	// 无论是否首次调用，都等后台重连协程彻底退出再返回
	client.wg.Wait()
	if !closed {
		return errAlreadyClosed
	}
	return err
}

type MQConfig struct {
	User         string `json:"user"`
	Pass         string `json:"pass"`
	Server       string `json:"server"`
	Vhost        string `json:"vhost"`
	ExchangeName string `json:"exchangename"`
	QueueName    string `json:"queuename"`
	Topic        string `json:"topic"`
	TLS          bool   `json:"tls"` // 为 true 时使用 amqps://
}
