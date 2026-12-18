// Package cache 提供 PnWind 内核最小化键值缓存抽象与默认内存实现。
//
// 设计原则：
//   - 接口刻意保持极简（Get / Set / Delete / DeletePrefix），底层以 []byte 存储，
//     单机默认使用有界并发安全的 MemoryStore（零外部依赖），多活部署时可直接实现 Store
//     对接 Redis 等分布式缓存并通过 app.SetCache(store) 替换，业务代码零改动。
//   - 提供 GetJSON / SetJSON / GetOrLoad 泛型助手，简化强类型对象读写。
package cache

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Store 是平台最小化键值缓存接口。
// 实现必须保证并发安全；ttl <= 0 表示永不过期（直至显式删除或容量淘汰）。
type Store interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
	Delete(ctx context.Context, keys ...string)
	DeletePrefix(ctx context.Context, prefix string)
}

type storeBox struct {
	store Store
}

var defaultStore atomic.Pointer[storeBox]

func init() {
	defaultStore.Store(&storeBox{store: NewMemoryStore(0)})
}

// Default 返回进程全局默认缓存实例（始终非 nil）。
func Default() Store {
	if box := defaultStore.Load(); box != nil && box.store != nil {
		return box.store
	}
	ms := NewMemoryStore(0)
	defaultStore.Store(&storeBox{store: ms})
	return ms
}

// SetDefault 替换全局默认缓存实例（传入 nil 时重置为全新默认内存缓存）。
func SetDefault(s Store) {
	if s == nil {
		s = NewMemoryStore(0)
	}
	defaultStore.Store(&storeBox{store: s})
}

// GetJSON 从缓存读取并反序列化为类型 T；缓存未命中或反序列化失败返回零值与 false。
func GetJSON[T any](ctx context.Context, s Store, key string) (T, bool) {
	var zero T
	if s == nil {
		return zero, false
	}
	raw, ok := s.Get(ctx, key)
	if !ok || len(raw) == 0 {
		return zero, false
	}
	var out T
	if err := json.Unmarshal(raw, &out); err != nil {
		return zero, false
	}
	return out, true
}

// SetJSON 将值序列化为 JSON 写入缓存。
func SetJSON[T any](ctx context.Context, s Store, key string, val T, ttl time.Duration) error {
	if s == nil {
		return nil
	}
	raw, err := json.Marshal(val)
	if err != nil {
		return err
	}
	s.Set(ctx, key, raw, ttl)
	return nil
}

// GetOrLoad 先查缓存，未命中时调用 loader 加载并回填缓存；loader 返回错误时不写入缓存。
func GetOrLoad[T any](ctx context.Context, s Store, key string, ttl time.Duration, loader func(context.Context) (T, error)) (T, error) {
	if v, ok := GetJSON[T](ctx, s, key); ok {
		return v, nil
	}
	v, err := loader(ctx)
	if err != nil {
		var zero T
		return zero, err
	}
	_ = SetJSON(ctx, s, key, v, ttl)
	return v, nil
}

// DefaultMaxEntries 是 MemoryStore 未指定上限时的默认最大条目数，防止无界增长。
const DefaultMaxEntries = 10000

type memEntry struct {
	data     []byte
	expireAt time.Time // 零值表示永不过期
}

func (e memEntry) expired(now time.Time) bool {
	return !e.expireAt.IsZero() && !now.Before(e.expireAt)
}

// MemoryStore 是并发安全、有界、支持 TTL 与前缀失效的进程内缓存实现。
// 内部采用惰性过期 + 满容清理策略，不额外起后台常驻协程，无退出泄漏风险。
type MemoryStore struct {
	mu         sync.RWMutex
	entries    map[string]memEntry
	maxEntries int
	nowFn      func() time.Time // 供单元测试注入可控时钟
}

// NewMemoryStore 创建一个内存缓存实例；maxEntries <= 0 时使用 DefaultMaxEntries。
func NewMemoryStore(maxEntries int) *MemoryStore {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	return &MemoryStore{
		entries:    make(map[string]memEntry),
		maxEntries: maxEntries,
		nowFn:      time.Now,
	}
}

func (m *MemoryStore) now() time.Time {
	if m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

// Get 读取指定键的值（返回拷贝切片，防止调用方修改内部缓存数据）。
func (m *MemoryStore) Get(_ context.Context, key string) ([]byte, bool) {
	now := m.now()
	m.mu.RLock()
	e, ok := m.entries[key]
	if !ok {
		m.mu.RUnlock()
		return nil, false
	}
	if e.expired(now) {
		m.mu.RUnlock()
		// 升级写锁后二次核验，避免误删并发刚写入的新值
		m.mu.Lock()
		if cur, exists := m.entries[key]; exists && cur.expired(m.now()) {
			delete(m.entries, key)
		}
		m.mu.Unlock()
		return nil, false
	}
	cp := append([]byte(nil), e.data...)
	m.mu.RUnlock()
	return cp, true
}

// Set 写入键值并设置过期时长；ttl <= 0 表示永不过期。
func (m *MemoryStore) Set(_ context.Context, key string, val []byte, ttl time.Duration) {
	if key == "" {
		return
	}
	now := m.now()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	cp := append([]byte(nil), val...)

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.entries[key]; !exists && len(m.entries) >= m.maxEntries {
		// 先清已过期项，尽量不淘汰有效热数据
		for k, e := range m.entries {
			if e.expired(now) {
				delete(m.entries, k)
			}
		}
		// 仍达上限时按随机 map 迭代淘汰至留出空位，确保内存严格有界
		for k := range m.entries {
			if len(m.entries) < m.maxEntries {
				break
			}
			delete(m.entries, k)
		}
	}
	m.entries[key] = memEntry{data: cp, expireAt: exp}
}

// Delete 删除一个或多个指定键。
func (m *MemoryStore) Delete(_ context.Context, keys ...string) {
	if len(keys) == 0 {
		return
	}
	m.mu.Lock()
	for _, k := range keys {
		delete(m.entries, k)
	}
	m.mu.Unlock()
}

// DeletePrefix 删除所有以 prefix 开头的键（prefix 为空时等价于清空全部缓存）。
func (m *MemoryStore) DeletePrefix(_ context.Context, prefix string) {
	m.mu.Lock()
	if prefix == "" {
		clear(m.entries)
		m.mu.Unlock()
		return
	}
	for k := range m.entries {
		if strings.HasPrefix(k, prefix) {
			delete(m.entries, k)
		}
	}
	m.mu.Unlock()
}

// Sweep 主动清理已过期条目并返回清理数量（可选，供定时巡检或测试调用）。
func (m *MemoryStore) Sweep() int {
	now := m.now()
	removed := 0
	m.mu.Lock()
	for k, e := range m.entries {
		if e.expired(now) {
			delete(m.entries, k)
			removed++
		}
	}
	m.mu.Unlock()
	return removed
}

// Len 返回当前内部存储条目总数（含尚未惰性清理的过期项）。
func (m *MemoryStore) Len() int {
	m.mu.RLock()
	n := len(m.entries)
	m.mu.RUnlock()
	return n
}

// Clear 清空所有缓存条目。
func (m *MemoryStore) Clear() {
	m.mu.Lock()
	clear(m.entries)
	m.mu.Unlock()
}
