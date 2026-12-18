// 文件职责：令牌活跃时间（db_sys_tokenlist.updated_at / ip）有界去重异步合并刷盘器。
//
// 并发与优雅退出约定：
//   - HTTP 热路径调用 RecordTouch 仅做内存去重登记（O(1)），零同步 DB UPDATE 锁行；
//   - StartTouchFlusher 注册至 pntask.Manager（tasks.Go），每 20s 以单条 PostgreSQL UNNEST 批量更新落库；
//   - 进程收到优雅退出 Quit 信号后先置停机标志再一次性排空全部待刷条目，保障活跃时间不丢失。
package session

import (
	"context"
	"reflect"
	"sync"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"
)

const (
	touchThrottle      = time.Minute      // 同一令牌同 IP 最小刷新间隔
	touchFlushInterval = 20 * time.Second // 批量刷盘周期
	touchBatchLimit    = 500              // 单条 UNNEST SQL 最大批次行数
	touchMaxPending    = 50000            // 内存缓冲有界上限，防异常情况 OOM
	touchWriteTimeout  = 5 * time.Second
)

type touchEntry struct {
	db database.Querier
	ip string
	ts time.Time
}

type touchBuffer struct {
	mu      sync.Mutex
	started bool
	dirty   map[string]touchEntry
}

func newTouchBuffer() *touchBuffer {
	return &touchBuffer{
		dirty: make(map[string]touchEntry),
	}
}

// RecordTouch 在满足 1 分钟节流或 IP 变化时登记异步活跃时间刷新；
// 若异步刷盘器尚未启动（如单元测试），不产生阻塞或多余后台协程。
func (s *Store) RecordTouch(db database.Querier, p *Principal, ip string, now time.Time) {
	if s == nil || db == nil || p == nil || p.Token.TokenId == "" {
		return
	}
	if !p.shouldTouch(ip, now) {
		return
	}
	s.touch.enqueue(db, p.Token.TokenId, ip, now)
}

func (b *touchBuffer) enqueue(db database.Querier, tokenID, ip string, now time.Time) {
	b.mu.Lock()
	if len(b.dirty) < touchMaxPending {
		b.dirty[tokenID] = touchEntry{db: db, ip: ip, ts: now}
	} else if _, exists := b.dirty[tokenID]; exists {
		b.dirty[tokenID] = touchEntry{db: db, ip: ip, ts: now}
	}
	b.mu.Unlock()
}

func (b *touchBuffer) discard(tokenIDs ...string) {
	if len(tokenIDs) == 0 {
		return
	}
	b.mu.Lock()
	for _, tid := range tokenIDs {
		delete(b.dirty, tid)
	}
	b.mu.Unlock()
}

func (b *touchBuffer) drainMap() map[string]touchEntry {
	b.mu.Lock()
	if len(b.dirty) == 0 {
		b.mu.Unlock()
		return nil
	}
	snap := b.dirty
	b.dirty = make(map[string]touchEntry)
	b.mu.Unlock()
	return snap
}

// StartTouchFlusher 启动令牌活跃时间异步合并刷盘协程（托管于 pntask.Manager，幂等）。
func (s *Store) StartTouchFlusher(tasks *pntask.Manager) error {
	if s == nil || tasks == nil {
		return nil
	}
	b := s.touch
	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return nil
	}
	if err := tasks.Go("session-touch-flusher", func(_ context.Context) error {
		b.run(tasks.Quit())
		return nil
	}); err != nil {
		b.mu.Unlock()
		return err
	}
	b.started = true
	b.mu.Unlock()
	return nil
}

// FlushNow 立即将当前缓冲中的全部活跃时间变更批量落库（供测试或主动刷新使用）。
func (s *Store) FlushNow(ctx context.Context) {
	if s == nil {
		return
	}
	flushTouchSnap(ctx, s.touch.drainMap())
}

func (b *touchBuffer) run(quit <-chan struct{}) {
	ticker := time.NewTicker(touchFlushInterval)
	defer ticker.Stop()

	for {
		select {
		case <-quit:
			b.mu.Lock()
			b.started = false
			b.mu.Unlock()
			flushTouchSnap(context.Background(), b.drainMap())
			return
		case <-ticker.C:
			flushTouchSnap(context.Background(), b.drainMap())
		}
	}
}

func flushTouchSnap(parent context.Context, snap map[string]touchEntry) {
	if len(snap) == 0 {
		return
	}
	if parent == nil {
		parent = context.Background()
	}

	type grouped struct {
		db   database.Querier
		tids []string
		ts   []time.Time
		ips  []string
	}
	// 使用小切片按 DB 分组（生产中几乎恒为 1 个主库池），并先判断动态类型可比性，杜绝非指针 mock 实现触发 interface map-key panic
	groups := make([]*grouped, 0, 1)
	findGroup := func(db database.Querier) *grouped {
		isComparable := reflect.TypeOf(db).Comparable()
		if isComparable {
			for _, g := range groups {
				if reflect.TypeOf(g.db).Comparable() && g.db == db {
					return g
				}
			}
		}
		g := &grouped{
			db:   db,
			tids: make([]string, 0, len(snap)),
			ts:   make([]time.Time, 0, len(snap)),
			ips:  make([]string, 0, len(snap)),
		}
		groups = append(groups, g)
		return g
	}
	for tid, e := range snap {
		if e.db == nil {
			continue
		}
		g := findGroup(e.db)
		g.tids = append(g.tids, tid)
		g.ts = append(g.ts, e.ts)
		g.ips = append(g.ips, e.ip)
	}

	const batchSQL = `UPDATE db_sys_tokenlist AS t
		SET updated_at = v.ts, ip = v.ip
		FROM UNNEST($1::varchar[], $2::timestamptz[], $3::varchar[]) AS v(token_id, ts, ip)
		WHERE t.token_id = v.token_id`

	for _, g := range groups {
		for start := 0; start < len(g.tids); start += touchBatchLimit {
			end := min(start+touchBatchLimit, len(g.tids))
			ctx, cancel := context.WithTimeout(parent, touchWriteTimeout)
			_, err := g.db.Exec(ctx, batchSQL, g.tids[start:end], g.ts[start:end], g.ips[start:end])
			cancel()
			if err != nil {
				log.Warnf("批量刷新令牌活跃时间失败（%d 条）: %v", end-start, err)
			}
		}
	}
}
