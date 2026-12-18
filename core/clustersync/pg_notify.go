// 文件职责：基于 PostgreSQL 原生 LISTEN/NOTIFY 的零中间件集群事件同步总线 PGNotifyBus。
//
// 并发与优雅退出约定：
//   - 仅在显式启用时占用 pgxpool 中的 1 条连接执行 LISTEN；
//   - Publish 优先在当前进程同步分发（0ms 生效）并附加 nodeID，再异步/同步发送 pg_notify；
//   - 载荷超过 6KB 自动降级为全主题清空（Keys=nil），绝不触碰 PostgreSQL 8000 字节 NOTIFY 上限；
//   - 后台监听协程注册在 pntask.Manager（tasks.Go），收到 Quit 信号立即取消 WaitForNotification 并归还连接退出；
//   - 发生断线时按指数退避（1s..15s）自动重连，重连成功立即在本地派发 TopicReconnect 清空各 L1 缓存防漏通知。
package clustersync

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sync"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"

	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// DefaultPGChannel 默认 PostgreSQL LISTEN/NOTIFY 频道名。
	DefaultPGChannel     = "pnwind_cluster_sync"
	pgNotifyMaxBytes     = 6144 // 低于 PostgreSQL 8000 字节上限的安全余量
	pgNotifyWriteTimeout = 3 * time.Second
	pgReconnectMinWait   = time.Second
	pgReconnectMaxWait   = 15 * time.Second
)

var validChannelRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// PGNotifyBus 基于 PostgreSQL 原生 LISTEN/NOTIFY 实现零外部中间件的跨节点实时缓存失效与踢线同步。
type PGNotifyBus struct {
	pool    *pgxpool.Pool
	channel string
	nodeID  string
	disp    dispatcher

	startMu sync.Mutex
	started bool
}

// NewPGNotifyBus 创建 PostgreSQL LISTEN/NOTIFY 同步总线；channel 留空使用 DefaultPGChannel。
func NewPGNotifyBus(pool *pgxpool.Pool, channel string) (*PGNotifyBus, error) {
	if pool == nil {
		return nil, errors.New("PGNotifyBus: 数据库连接池不能为空")
	}
	if channel == "" {
		channel = DefaultPGChannel
	}
	if !validChannelRe.MatchString(channel) {
		return nil, fmt.Errorf("PGNotifyBus: 非法的频道名称 %q", channel)
	}
	return &PGNotifyBus{
		pool:    pool,
		channel: channel,
		nodeID:  newNodeID(),
	}, nil
}

func (b *PGNotifyBus) Mode() string { return "pg" }

func (b *PGNotifyBus) Subscribe(fn func(Event)) func() {
	return b.disp.subscribe(fn)
}

// Publish 先在本节点立即生效（0ms），再通过 PostgreSQL pg_notify 通知集群其余节点。
func (b *PGNotifyBus) Publish(ctx context.Context, ev Event) error {
	ev.Origin = b.nodeID
	b.disp.emitLocal(ev)

	if b.pool == nil {
		return nil
	}
	payload, err := encodeEventPayload(ev)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	pubCtx, cancel := context.WithTimeout(ctx, pgNotifyWriteTimeout)
	defer cancel()

	if _, err := b.pool.Exec(pubCtx, "SELECT pg_notify($1, $2)", b.channel, payload); err != nil {
		log.Warnf("clustersync pg_notify 发送失败 topic=%s: %v", ev.Topic, err)
		return err
	}
	return nil
}

// encodeEventPayload 将事件编码为 JSON 字符串；若 Keys 过多导致超过 6KB 安全阈值，自动退化为无 Keys 的全主题失效通知。
func encodeEventPayload(ev Event) (string, error) {
	raw, err := json.Marshal(ev)
	if err != nil {
		return "", err
	}
	if len(raw) <= pgNotifyMaxBytes {
		return string(raw), nil
	}
	compact := Event{Origin: ev.Origin, Topic: ev.Topic}
	raw, err = json.Marshal(compact)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// Start 将常驻 LISTEN 监听协程登记到任务管理器（幂等）；进程退出时随 Quit 信号立即取消等待并释放连接。
func (b *PGNotifyBus) Start(tasks *pntask.Manager) error {
	if tasks == nil {
		return errors.New("PGNotifyBus: 任务管理器不能为空")
	}
	b.startMu.Lock()
	defer b.startMu.Unlock()
	if b.started {
		return nil
	}
	if err := tasks.Go("cluster-sync-pg-listen", func(_ context.Context) error {
		b.runLoop(tasks.Quit())
		return nil
	}); err != nil {
		return err
	}
	b.started = true
	log.Printf("clustersync: 已启用 PostgreSQL LISTEN/NOTIFY 多活同步频道 [%s]", b.channel)
	return nil
}

func (b *PGNotifyBus) runLoop(quit <-chan struct{}) {
	baseCtx, cancel := context.WithCancel(context.Background())
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		select {
		case <-quit:
			cancel()
		case <-baseCtx.Done():
		}
	}()
	defer func() {
		cancel()
		<-watchDone
	}()

	backoff := pgReconnectMinWait
	connectedOnce := false

	for {
		select {
		case <-quit:
			return
		default:
		}

		err := b.listenOnce(baseCtx, connectedOnce)
		if baseCtx.Err() != nil {
			return
		}
		if err == nil {
			backoff = pgReconnectMinWait
			connectedOnce = true
			continue
		}

		log.Warnf("clustersync PG LISTEN 连接中断，%s 后重试: %v", backoff, err)
		timer := time.NewTimer(backoff)
		select {
		case <-quit:
			timer.Stop()
			return
		case <-timer.C:
		}
		backoff = min(backoff*2, pgReconnectMaxWait)
		connectedOnce = true
	}
}

func (b *PGNotifyBus) listenOnce(ctx context.Context, isReconnect bool) error {
	conn, err := b.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()

	// b.channel 构造期已通过严格正则 ^[a-zA-Z_][a-zA-Z0-9_]{0,62}$ 校验
	if _, err := conn.Exec(ctx, "LISTEN "+b.channel); err != nil {
		return err
	}
	// 退出或归还连接前尽力清理 LISTEN 状态，避免该物理连接在池中被复用期间继续接收异步通知
	defer func() {
		if !conn.Conn().IsClosed() {
			uCtx, uCancel := context.WithTimeout(context.Background(), time.Second)
			_, _ = conn.Exec(uCtx, "UNLISTEN "+b.channel)
			uCancel()
		}
	}()
	if isReconnect {
		// 断线重连后防御性触发本地全量 L1 失效，防止断联窗口漏收跨节点广播
		b.disp.emitLocal(Event{Origin: b.nodeID, Topic: TopicReconnect})
	}

	for {
		n, err := conn.Conn().WaitForNotification(ctx)
		if err != nil {
			return err
		}
		var ev Event
		if uerr := json.Unmarshal([]byte(n.Payload), &ev); uerr != nil {
			log.Warnf("clustersync 忽略非法通知载荷: %v", uerr)
			continue
		}
		// 跳过本节点自己发出的广播（Publish 时已 0ms 本地生效）
		if ev.Origin == b.nodeID {
			continue
		}
		b.disp.emitLocal(ev)
	}
}
