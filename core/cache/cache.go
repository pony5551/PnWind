// Package cache 提供 PnWind 内核最小化键值缓存抽象与高性能默认内存实现。
//
// 设计原则：
//   - Store 接口保持极简（Get / Set / Delete / DeletePrefix），底层以 []byte 存储，
//     单机默认使用 16 分片有界并发安全 MemoryStore（零外部依赖、O(1) 采样淘汰、无持锁全表扫描），
//     多活部署时可直接实现 Store 对接 Redis 等分布式缓存并通过 app.SetCache(store) 替换，业务代码零改动。
//   - GetOrLoad 内置 singleflight 合并同键并发回源，彻底消除缓存失效瞬间的数据库惊群击穿。
//   - 可选 AtomicPopStore 接口支持原子读取并删除（用于 OIDC 一次性换票等场景，MemoryStore 原生实现，Redis 可对接 GETDEL）。
package cache

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

// Store 是平台最小化键值缓存接口。
// 实现必须保证并发安全；ttl <= 0 表示永不过期（直至显式删除或容量淘汰）。
type Store interface {
	Get(ctx context.Context, key string) ([]byte, bool)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration)
	Delete(ctx context.Context, keys ...string)
	DeletePrefix(ctx context.Context, prefix string)
}

// AtomicPopStore 是支持原子「读取并删除」的可选扩展接口（供一次性票据/验证码等场景使用）。
// MemoryStore 原生实现；分布式 Redis 适配器可直接映射至 GETDEL 或 Lua 原子脚本。
type AtomicPopStore interface {
	GetAndDelete(ctx context.Context, key string) ([]byte, bool)
}

type storeBox struct {
	store Store
}

var (
	defaultStore atomic.Pointer[storeBox]
	sfGroup      singleflight.Group
)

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

// IsLocalStore 判断 s 是否为进程内默认内存缓存（未替换为外部 Redis 等分布式存储）。
func IsLocalStore(s Store) bool {
	if s == nil {
		return true
	}
	_, ok := s.(*MemoryStore)
	return ok
}

// GetAndDelete 原子读取并删除指定键；若底层 Store 实现 AtomicPopStore 则走原子路径，否则退化为 Get + Delete。
func GetAndDelete(ctx context.Context, s Store, key string) ([]byte, bool) {
	if s == nil || key == "" {
		return nil, false
	}
	if popper, ok := s.(AtomicPopStore); ok {
		return popper.GetAndDelete(ctx, key)
	}
	raw, ok := s.Get(ctx, key)
	if ok {
		s.Delete(ctx, key)
	}
	return raw, ok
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

// defaultSingleflightTimeout 是 GetOrLoad 隔离首个调用方取消后的默认回源保底超时，
// 防止所有调用方提前取消且外层未设 deadline 时后台回源协程无限挂起。
const defaultSingleflightTimeout = 30 * time.Second

// detachSingleflightCtx 构造独立于首个调用方取消与短超时的回源上下文（避免 caller1 断连或极短超时毒害同键其他并发等待者），
// 仅保留比默认保底超时更长的 deadline，否则统一施加 defaultSingleflightTimeout（30s）安全上限，杜绝后台协程泄漏。
func detachSingleflightCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), defaultSingleflightTimeout)
	}
	base := context.WithoutCancel(ctx)
	if dl, ok := ctx.Deadline(); ok && time.Until(dl) > defaultSingleflightTimeout {
		return context.WithDeadline(base, dl)
	}
	return context.WithTimeout(base, defaultSingleflightTimeout)
}

// GetOrLoad 先查缓存，未命中时经 singleflight 合并同键并发回源并回填缓存；loader 返回错误时不写入缓存。
// 取消隔离语义：通过 DoChan + WithoutCancel 确保单个调用方取消时立即返回 ctx.Err()，同时不连带取消同键其他并发等待者的共享回源。
func GetOrLoad[T any](ctx context.Context, s Store, key string, ttl time.Duration, loader func(context.Context) (T, error)) (T, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if v, ok := GetJSON[T](ctx, s, key); ok {
		return v, nil
	}
	sfKey := fmt.Sprintf("%p|%s", s, key)
	ch := sfGroup.DoChan(sfKey, func() (any, error) {
		loadCtx, cancel := detachSingleflightCtx(ctx)
		defer cancel()
		// 二次检查：等待 singleflight 期间可能已有前序调用回填
		if v, ok := GetJSON[T](loadCtx, s, key); ok {
			return v, nil
		}
		loaded, loadErr := loader(loadCtx)
		if loadErr != nil {
			return nil, loadErr
		}
		_ = SetJSON(loadCtx, s, key, loaded, ttl)
		return loaded, nil
	})
	select {
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			var zero T
			return zero, res.Err
		}
		return res.Val.(T), nil
	}
}

// -------------------------------------------------------------------------
// 16 分片有界内存缓存 MemoryStore（O(1) 随机采样淘汰，无持锁全表扫描）
// -------------------------------------------------------------------------

const (
	// DefaultMaxEntries 是 MemoryStore 未指定上限时的默认最大条目数，防止无界增长。
	DefaultMaxEntries = 10000
	memStoreShards    = 16
	evictSampleLimit  = 8 // 满容时最多抽样 8 项淘汰过期或最早到期项，确保写锁 O(1)
)

type memEntry struct {
	data     []byte
	expireAt time.Time // 零值表示永不过期
}

func (e memEntry) expired(now time.Time) bool {
	return !e.expireAt.IsZero() && !now.Before(e.expireAt)
}

type memShard struct {
	mu      sync.RWMutex
	entries map[string]memEntry
}

// MemoryStore 是 16 分片并发安全、严格有界、支持 TTL、原子弹出与前缀失效的进程内缓存实现。
// 采用惰性过期 + O(1) 抽样淘汰策略，不额外起后台常驻协程，无退出泄漏风险。
type MemoryStore struct {
	shards     [memStoreShards]memShard
	maxEntries int
	total      atomic.Int64
	nowFn      func() time.Time // 供单元测试注入可控时钟
}

// NewMemoryStore 创建一个 16 分片内存缓存实例；maxEntries <= 0 时使用 DefaultMaxEntries。
func NewMemoryStore(maxEntries int) *MemoryStore {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	m := &MemoryStore{
		maxEntries: maxEntries,
		nowFn:      time.Now,
	}
	for i := range m.shards {
		m.shards[i].entries = make(map[string]memEntry)
	}
	return m
}

func fnv1aString(s string) uint64 {
	const (
		offset64 uint64 = 14695981039346656037
		prime64  uint64 = 1099511628211
	)
	h := offset64
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

func (m *MemoryStore) shardFor(key string) *memShard {
	return &m.shards[fnv1aString(key)&(memStoreShards-1)]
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
	sh := m.shardFor(key)
	sh.mu.RLock()
	e, ok := sh.entries[key]
	if !ok {
		sh.mu.RUnlock()
		return nil, false
	}
	if e.expired(now) {
		sh.mu.RUnlock()
		sh.mu.Lock()
		if cur, exists := sh.entries[key]; exists && cur.expired(m.now()) {
			delete(sh.entries, key)
			m.total.Add(-1)
		}
		sh.mu.Unlock()
		return nil, false
	}
	cp := append([]byte(nil), e.data...)
	sh.mu.RUnlock()
	return cp, true
}

// GetAndDelete 原子读取并删除指定键；键不存在或已过期时返回 (nil, false)。
func (m *MemoryStore) GetAndDelete(_ context.Context, key string) ([]byte, bool) {
	if key == "" {
		return nil, false
	}
	now := m.now()
	sh := m.shardFor(key)
	sh.mu.Lock()
	e, ok := sh.entries[key]
	if ok {
		delete(sh.entries, key)
		m.total.Add(-1)
	}
	sh.mu.Unlock()
	if !ok || e.expired(now) {
		return nil, false
	}
	return append([]byte(nil), e.data...), true
}

// evictOneLocked 在持有分片写锁时 O(1) 抽样淘汰 1 个过期项或最早到期项，返回是否成功移除。
func evictOneLocked(entries map[string]memEntry, now time.Time) bool {
	if len(entries) == 0 {
		return false
	}
	var (
		victimKey string
		victimExp time.Time
		hasVictim bool
		sampled   int
	)
	for k, e := range entries {
		if e.expired(now) {
			delete(entries, k)
			return true
		}
		if !hasVictim || (!e.expireAt.IsZero() && (victimExp.IsZero() || e.expireAt.Before(victimExp))) {
			victimKey = k
			victimExp = e.expireAt
			hasVictim = true
		}
		sampled++
		if sampled >= evictSampleLimit {
			break
		}
	}
	if hasVictim {
		delete(entries, victimKey)
		return true
	}
	return false
}

// evictOtherShard 在当前分片为空但总条数达到上限时，从其他非空分片抽样淘汰 1 项，保障严格总容量上限。
func (m *MemoryStore) evictOtherShard(skip *memShard, now time.Time) {
	for i := range m.shards {
		sh := &m.shards[i]
		if sh == skip {
			continue
		}
		sh.mu.Lock()
		evicted := evictOneLocked(sh.entries, now)
		if evicted {
			m.total.Add(-1)
		}
		sh.mu.Unlock()
		if evicted {
			return
		}
	}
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

	sh := m.shardFor(key)
	sh.mu.Lock()
	_, exists := sh.entries[key]
	if !exists && int(m.total.Load()) >= m.maxEntries {
		if evictOneLocked(sh.entries, now) {
			m.total.Add(-1)
		} else {
			sh.mu.Unlock()
			m.evictOtherShard(sh, now)
			sh.mu.Lock()
			_, exists = sh.entries[key]
		}
	}
	sh.entries[key] = memEntry{data: cp, expireAt: exp}
	if !exists {
		m.total.Add(1)
	}
	sh.mu.Unlock()
}

// Delete 删除一个或多个指定键。
func (m *MemoryStore) Delete(_ context.Context, keys ...string) {
	for _, k := range keys {
		if k == "" {
			continue
		}
		sh := m.shardFor(k)
		sh.mu.Lock()
		if _, ok := sh.entries[k]; ok {
			delete(sh.entries, k)
			m.total.Add(-1)
		}
		sh.mu.Unlock()
	}
}

// DeletePrefix 删除所有以 prefix 开头的键（prefix 为空时等价于清空全部缓存）。
func (m *MemoryStore) DeletePrefix(_ context.Context, prefix string) {
	if prefix == "" {
		m.Clear()
		return
	}
	for i := range m.shards {
		sh := &m.shards[i]
		sh.mu.Lock()
		var removed int64
		for k := range sh.entries {
			if strings.HasPrefix(k, prefix) {
				delete(sh.entries, k)
				removed++
			}
		}
		if removed > 0 {
			m.total.Add(-removed)
		}
		sh.mu.Unlock()
	}
}

// Sweep 主动清理已过期条目并返回清理数量（可选，供定时巡检或测试调用）。
func (m *MemoryStore) Sweep() int {
	now := m.now()
	var removed int64
	for i := range m.shards {
		sh := &m.shards[i]
		sh.mu.Lock()
		var n int64
		for k, e := range sh.entries {
			if e.expired(now) {
				delete(sh.entries, k)
				n++
			}
		}
		if n > 0 {
			m.total.Add(-n)
			removed += n
		}
		sh.mu.Unlock()
	}
	return int(removed)
}

// Len 返回当前内部存储条目总数（含尚未惰性清理的过期项）。
func (m *MemoryStore) Len() int {
	if n := m.total.Load(); n > 0 {
		return int(n)
	}
	return 0
}

// Clear 清空所有缓存条目。
func (m *MemoryStore) Clear() {
	for i := range m.shards {
		sh := &m.shards[i]
		sh.mu.Lock()
		if n := int64(len(sh.entries)); n > 0 {
			clear(sh.entries)
			m.total.Add(-n)
		}
		sh.mu.Unlock()
	}
}
