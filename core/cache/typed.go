// 文件职责：16 分片有界泛型只读对象缓存 TypedCache[K, V]，供热路径直接缓存不可变结构体/指针，
// 零 JSON 编解码与字节拷贝开销，并内置 singleflight 防缓存击穿。
package cache

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"golang.org/x/sync/singleflight"
)

type typedEntry[V any] struct {
	val      V
	expireAt time.Time
}

func (e typedEntry[V]) expired(now time.Time) bool {
	return !e.expireAt.IsZero() && !now.Before(e.expireAt)
}

type typedShard[K comparable, V any] struct {
	mu      sync.RWMutex
	entries map[K]typedEntry[V]
}

// TypedCache 是面向极高频热路径（会话 Principal、工作台指标、部门子树等）的 16 分片有界泛型缓存。
// 约束：调用方存入的 V 应当为只读不可变值（或不再被原地修改的只读指针/切片），以获得零拷贝、零序列化读取性能。
type TypedCache[K comparable, V any] struct {
	shards     [memStoreShards]typedShard[K, V]
	hashFn     func(K) uint64
	maxEntries int
	total      atomic.Int64
	sf         singleflight.Group
	nowFn      func() time.Time
}

// NewStringTypedCache 创建键为 string 的 16 分片有界泛型只读缓存。
func NewStringTypedCache[V any](maxEntries int) *TypedCache[string, V] {
	return NewTypedCache[string, V](maxEntries, fnv1aString)
}

// NewTypedCache 创建自定义哈希函数的 16 分片有界泛型只读缓存。
func NewTypedCache[K comparable, V any](maxEntries int, hashFn func(K) uint64) *TypedCache[K, V] {
	if maxEntries <= 0 {
		maxEntries = DefaultMaxEntries
	}
	if hashFn == nil {
		hashFn = func(k K) uint64 { return fnv1aString(fmt.Sprint(k)) }
	}
	tc := &TypedCache[K, V]{
		hashFn:     hashFn,
		maxEntries: maxEntries,
		nowFn:      time.Now,
	}
	for i := range tc.shards {
		tc.shards[i].entries = make(map[K]typedEntry[V])
	}
	return tc
}

func (tc *TypedCache[K, V]) now() time.Time {
	if tc.nowFn != nil {
		return tc.nowFn()
	}
	return time.Now()
}

func (tc *TypedCache[K, V]) shardFor(key K) *typedShard[K, V] {
	return &tc.shards[tc.hashFn(key)&(memStoreShards-1)]
}

// Get 读取缓存值（零拷贝、零反序列化）；不存在或已过期时返回零值与 false。
func (tc *TypedCache[K, V]) Get(key K) (V, bool) {
	var zero V
	now := tc.now()
	sh := tc.shardFor(key)
	sh.mu.RLock()
	e, ok := sh.entries[key]
	if !ok {
		sh.mu.RUnlock()
		return zero, false
	}
	if e.expired(now) {
		sh.mu.RUnlock()
		sh.mu.Lock()
		if cur, exists := sh.entries[key]; exists && cur.expired(tc.now()) {
			delete(sh.entries, key)
			tc.total.Add(-1)
		}
		sh.mu.Unlock()
		return zero, false
	}
	sh.mu.RUnlock()
	return e.val, true
}

// Set 写入缓存值并设置 TTL（ttl <= 0 表示永不过期）；满容时 O(1) 抽样淘汰。
func (tc *TypedCache[K, V]) Set(key K, val V, ttl time.Duration) {
	now := tc.now()
	var exp time.Time
	if ttl > 0 {
		exp = now.Add(ttl)
	}
	sh := tc.shardFor(key)
	sh.mu.Lock()
	_, exists := sh.entries[key]
	if !exists && int(tc.total.Load()) >= tc.maxEntries {
		if evictTypedOneLocked(sh.entries, now) {
			tc.total.Add(-1)
		} else {
			sh.mu.Unlock()
			tc.evictOtherShard(sh, now)
			sh.mu.Lock()
			_, exists = sh.entries[key]
		}
	}
	sh.entries[key] = typedEntry[V]{val: val, expireAt: exp}
	if !exists {
		tc.total.Add(1)
	}
	sh.mu.Unlock()
}

func evictTypedOneLocked[K comparable, V any](entries map[K]typedEntry[V], now time.Time) bool {
	if len(entries) == 0 {
		return false
	}
	var (
		victimKey K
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

func (tc *TypedCache[K, V]) evictOtherShard(skip *typedShard[K, V], now time.Time) {
	for i := range tc.shards {
		sh := &tc.shards[i]
		if sh == skip {
			continue
		}
		sh.mu.Lock()
		evicted := evictTypedOneLocked(sh.entries, now)
		if evicted {
			tc.total.Add(-1)
		}
		sh.mu.Unlock()
		if evicted {
			return
		}
	}
}

// GetOrLoad 先读缓存，未命中时经 singleflight 合并并发加载并回填缓存；loader 报错时不缓存。
// 取消隔离语义：通过 DoChan + detachSingleflightCtx 确保首个调用方提前取消时立即返回 ctx.Err()，
// 且不会连带取消同一 singleflight 组内其他未取消的并发等待者。
func (tc *TypedCache[K, V]) GetOrLoad(ctx context.Context, key K, ttl time.Duration, loader func(context.Context) (V, error)) (V, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if v, ok := tc.Get(key); ok {
		return v, nil
	}
	ch := tc.sf.DoChan(fmt.Sprint(key), func() (any, error) {
		if v, ok := tc.Get(key); ok {
			return v, nil
		}
		loadCtx, cancel := detachSingleflightCtx(ctx)
		defer cancel()
		loaded, loadErr := loader(loadCtx)
		if loadErr != nil {
			return nil, loadErr
		}
		tc.Set(key, loaded, ttl)
		return loaded, nil
	})
	select {
	case <-ctx.Done():
		var zero V
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			var zero V
			return zero, res.Err
		}
		return res.Val.(V), nil
	}
}

// Delete 删除一个或多个指定键。
func (tc *TypedCache[K, V]) Delete(keys ...K) {
	for _, k := range keys {
		sh := tc.shardFor(k)
		sh.mu.Lock()
		if _, ok := sh.entries[k]; ok {
			delete(sh.entries, k)
			tc.total.Add(-1)
		}
		sh.mu.Unlock()
	}
}

// DeleteFunc 按条件删除所有匹配的条目（逐分片加锁，不阻塞全局）。
func (tc *TypedCache[K, V]) DeleteFunc(pred func(K, V) bool) int {
	if pred == nil {
		return 0
	}
	var removed int64
	for i := range tc.shards {
		sh := &tc.shards[i]
		sh.mu.Lock()
		var n int64
		for k, e := range sh.entries {
			if pred(k, e.val) {
				delete(sh.entries, k)
				n++
			}
		}
		if n > 0 {
			tc.total.Add(-n)
			removed += n
		}
		sh.mu.Unlock()
	}
	return int(removed)
}

// Clear 清空所有缓存条目。
func (tc *TypedCache[K, V]) Clear() {
	for i := range tc.shards {
		sh := &tc.shards[i]
		sh.mu.Lock()
		if n := int64(len(sh.entries)); n > 0 {
			clear(sh.entries)
			tc.total.Add(-n)
		}
		sh.mu.Unlock()
	}
}

// Len 返回当前条目总数。
func (tc *TypedCache[K, V]) Len() int {
	if n := tc.total.Load(); n > 0 {
		return int(n)
	}
	return 0
}
