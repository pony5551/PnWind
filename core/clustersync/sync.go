// Package clustersync 提供面向单机、PostgreSQL 原生 LISTEN/NOTIFY 与外接 Redis Pub/Sub 三种形态的
// 极简集群失效与事件广播抽象。
//
// 设计原则：
//   - 默认使用 LocalBus（单机零连接、零后台协程、0ms 同步本地失效）；
//   - 配置开启 PostgreSQL 模式（PGNotifyBus）时，复用 pgxpool 单条常驻连接执行 LISTEN/NOTIFY，
//     无需部署 Redis 即可在多实例集群中 < 5ms 广播会话吊销、菜单/部门/系统参数缓存失效与踢线；
//   - 高并发大集群使用 Redis 时，仅需实现 4 方法 Bus 接口并通过 app.SetClusterSync(redisBus) 注入即可无缝切换。
package clustersync

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"sync"
	"sync/atomic"

	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"
)

// Topic 标识集群广播事件的失效主题。
type Topic string

const (
	// TopicSessionRevoke 会话吊销事件：Keys 为 token_id 或 "u:<user_id>"，为空时清空全量 L1 会话缓存。
	TopicSessionRevoke Topic = "session_revoke"
	// TopicMenuChanged 菜单或按钮权限元数据变更事件。
	TopicMenuChanged Topic = "menu_changed"
	// TopicDeptChanged 部门表变更事件（通知各节点失效 DataScope 部门子树缓存）。
	TopicDeptChanged Topic = "dept_changed"
	// TopicConfigReload 系统参数表变更事件（通知各节点重载 SysConfigCache）。
	TopicConfigReload Topic = "config_reload"
	// TopicReconnect 跨节点传输通道断线重连后在本地触发，提示所有订阅方防御性清空本地 L1 缓存。
	TopicReconnect Topic = "reconnect"
)

// Event 表示一次跨节点缓存失效或踢线广播载荷。
type Event struct {
	Origin string   `json:"o,omitempty"` // 发送节点随机标识，接收方据此跳过自身回环广播
	Topic  Topic    `json:"t"`
	Keys   []string `json:"k,omitempty"`
}

// Bus 定义平台级三模式统一集群同步契约（Local / PostgreSQL LISTEN-NOTIFY / Redis Pub-Sub）。
type Bus interface {
	// Publish 发布一条失效事件：本地订阅方优先同步生效（0ms），分布式模式再向集群广播。
	Publish(ctx context.Context, ev Event) error
	// Subscribe 注册本地订阅回调，返回幂等取消函数；订阅回调在独立 recover 保护下执行。
	Subscribe(fn func(Event)) (unsubscribe func())
	// Start 将底层后台监听循环登记到 pntask.Manager（单机 LocalBus 为空操作）。
	Start(tasks *pntask.Manager) error
	// Mode 返回当前运行模式标识（"local" / "pg" / "redis" 等）。
	Mode() string
}

type busBox struct {
	bus Bus
}

var (
	defaultBus    atomic.Pointer[busBox]
	globalMu      sync.Mutex
	globalDisp    dispatcher
	globalUnsubFn func()
)

func init() {
	SetDefault(NewLocalBus())
}

// Default 返回进程全局默认集群同步总线（始终非 nil，默认为单机 LocalBus）。
func Default() Bus {
	if box := defaultBus.Load(); box != nil && box.bus != nil {
		return box.bus
	}
	lb := NewLocalBus()
	SetDefault(lb)
	return lb
}

// SetDefault 替换进程全局默认集群同步总线（传入 nil 时重置为全新单机 LocalBus），
// 并自动将经由 SubscribeDefault 注册的全部全局订阅者无缝迁移至新总线，杜绝初始化先后导致的漏订阅。
func SetDefault(b Bus) {
	if b == nil {
		b = NewLocalBus()
	}
	globalMu.Lock()
	defer globalMu.Unlock()
	if globalUnsubFn != nil {
		globalUnsubFn()
		globalUnsubFn = nil
	}
	globalUnsubFn = b.Subscribe(func(ev Event) {
		globalDisp.emitLocal(ev)
	})
	defaultBus.Store(&busBox{bus: b})
}

// SubscribeDefault 注册跨默认总线切换持久生效的全局订阅者（推荐底座缓存模块使用）。
func SubscribeDefault(fn func(Event)) func() {
	return globalDisp.subscribe(fn)
}

// PublishDefault 经由当前全局默认总线发布集群失效事件。
func PublishDefault(ctx context.Context, ev Event) error {
	return Default().Publish(ctx, ev)
}

func newNodeID() string {
	var raw [6]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

type subItem struct {
	id uint64
	fn func(Event)
}

// dispatcher 负责进程内订阅者管理与安全广播，供 LocalBus、PGNotifyBus 与外部自定义 Bus 复用。
type dispatcher struct {
	mu     sync.RWMutex
	nextID atomic.Uint64
	subs   []subItem
}

func (d *dispatcher) subscribe(fn func(Event)) func() {
	if fn == nil {
		return func() {}
	}
	id := d.nextID.Add(1)
	d.mu.Lock()
	d.subs = append(d.subs, subItem{id: id, fn: fn})
	d.mu.Unlock()
	return func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		for i := range d.subs {
			if d.subs[i].id == id {
				d.subs = append(d.subs[:i], d.subs[i+1:]...)
				return
			}
		}
	}
}

func (d *dispatcher) emitLocal(ev Event) {
	d.mu.RLock()
	if len(d.subs) == 0 {
		d.mu.RUnlock()
		return
	}
	snap := make([]func(Event), len(d.subs))
	for i := range d.subs {
		snap[i] = d.subs[i].fn
	}
	d.mu.RUnlock()

	for _, fn := range snap {
		cloned := Event{
			Origin: ev.Origin,
			Topic:  ev.Topic,
			Keys:   append([]string(nil), ev.Keys...),
		}
		func() {
			defer func() {
				if r := recover(); r != nil {
					log.Errorf("clustersync 订阅回调 panic topic=%s: %v", cloned.Topic, r)
				}
			}()
			fn(cloned)
		}()
	}
}

// LocalBus 是默认单机模式实现：零后台协程、零网络连接，Publish 立即在当前进程同步生效。
type LocalBus struct {
	nodeID string
	disp   dispatcher
}

// NewLocalBus 创建单机模式同步总线。
func NewLocalBus() *LocalBus {
	return &LocalBus{nodeID: newNodeID()}
}

func (b *LocalBus) Publish(_ context.Context, ev Event) error {
	if ev.Origin == "" {
		ev.Origin = b.nodeID
	}
	b.disp.emitLocal(ev)
	return nil
}

func (b *LocalBus) Subscribe(fn func(Event)) func() { return b.disp.subscribe(fn) }
func (b *LocalBus) Start(_ *pntask.Manager) error   { return nil }
func (b *LocalBus) Mode() string                    { return "local" }
