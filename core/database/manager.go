// 文件职责：多数据库实例注册中心 Manager（PostgreSQL *pgxpool.Pool 与 ClickHouse *sql.DB 分池隔离管理）
// 及可选零开销慢 SQL 追踪器 slowQueryTracer。
//
// 并发与锁序约定：
//   - Manager.mu 仅保护内存 map（pg / ch）的极短读写与快照拷贝；
//   - 所有网络 I/O（Open 建连、Ping 探活、Close 关闭连接池）一律在释放 mu 之后执行，绝不持锁阻塞。
package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	log "github.com/pony5551/PnWind/core/pnlogrus"

	_ "github.com/ClickHouse/clickhouse-go/v2" // 注册 clickhouse database/sql 驱动，保留 ClickHouse 完整支持
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PoolStats 描述单个数据库连接池的实时运行态指标，可供监控接口或工作台采集。
type PoolStats struct {
	Tag                  string `json:"tag"`
	Driver               string `json:"driver"`
	MaxConns             int32  `json:"max_conns"`
	TotalConns           int32  `json:"total_conns"`
	AcquiredConns        int32  `json:"acquired_conns"`
	IdleConns            int32  `json:"idle_conns"`
	AcquireCount         int64  `json:"acquire_count"`
	EmptyAcquireCount    int64  `json:"empty_acquire_count"`
	CanceledAcquireCount int64  `json:"canceled_acquire_count"`
	AcquireDurationMs    int64  `json:"acquire_duration_ms"`
}

type pgEntry struct {
	cfg  Config
	pool *pgxpool.Pool
}

type chEntry struct {
	cfg Config
	db  *sql.DB
}

// poolSnapshot 是 Manager 内部维护的只读 PostgreSQL 连接池快照，通过 atomic.Pointer 原子发布，
// 让高频请求热路径（MainPool / LookupPG / PG）完全无锁且零堆分配。
type poolSnapshot struct {
	pg   map[string]*pgxpool.Pool
	main *pgxpool.Pool
	db2  *pgxpool.Pool
}

// Manager 统一托管应用内全部 PostgreSQL（*pgxpool.Pool）与 ClickHouse（*sql.DB）连接池。
// 零值不可直接使用，请通过 NewManager 创建。
type Manager struct {
	mu   sync.RWMutex
	pg   map[string]*pgEntry
	ch   map[string]*chEntry
	snap atomic.Pointer[poolSnapshot]
}

// NewManager 创建一个空的多数据库连接管理器。
func NewManager() *Manager {
	m := &Manager{
		pg: make(map[string]*pgEntry),
		ch: make(map[string]*chEntry),
	}
	m.snap.Store(&poolSnapshot{pg: map[string]*pgxpool.Pool{}})
	return m
}

// rebuildSnapLocked 在持有 m.mu 写锁时重建不可变连接池快照并原子替换，供无锁热路径读取。
func (m *Manager) rebuildSnapLocked() {
	pgMap := make(map[string]*pgxpool.Pool, len(m.pg))
	for tag, e := range m.pg {
		if e != nil && e.pool != nil {
			pgMap[tag] = e.pool
		}
	}
	m.snap.Store(&poolSnapshot{
		pg:   pgMap,
		main: pgMap["db1"],
		db2:  pgMap["db2"],
	})
}

// OpenPG 独立打开一个经过生产调优的 PostgreSQL 原生 *pgxpool.Pool 并立即 Ping 验通。
// 既供 Manager 内部使用，也可供独立高并发 API 进程直接按需创建连接池。
func OpenPG(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	poolCfg, err := cfg.BuildPGXPoolConfig()
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("初始化数据库 [%s] 连接池失败: %w", cfg.Tag, err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("连接数据库 [%s] 失败: %w", cfg.Tag, err)
	}
	return pool, nil
}

// OpenClickHouse 独立打开一个 ClickHouse 标准库 *sql.DB 连接池并立即 PingContext 验通。
func OpenClickHouse(ctx context.Context, cfg Config) (*sql.DB, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	if cfg.Driver != "clickhouse" {
		return nil, fmt.Errorf("数据库 [%s] 驱动为 %q，无法打开 ClickHouse 连接", cfg.Tag, cfg.Driver)
	}
	db, err := sql.Open("clickhouse", cfg.ClickHouseDSN())
	if err != nil {
		return nil, fmt.Errorf("初始化 ClickHouse [%s] 失败: %w", cfg.Tag, err)
	}
	maxConns := cfg.MaxConns
	if maxConns <= 0 {
		maxConns = defaultMaxConns
	}
	minConns := cfg.MinConns
	if minConns <= 0 {
		minConns = defaultMinConns
	}
	if minConns > maxConns {
		minConns = maxConns
	}
	lifetimeMin := cfg.ConnMaxLifetimeMin
	if lifetimeMin <= 0 {
		lifetimeMin = defaultMaxLifetimeMin
	}
	idleMin := cfg.ConnMaxIdleMin
	if idleMin <= 0 {
		idleMin = defaultMaxIdleMin
	}
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(minConns)
	db.SetConnMaxLifetime(time.Duration(lifetimeMin) * time.Minute)
	db.SetConnMaxIdleTime(time.Duration(idleMin) * time.Minute)

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("连接数据库 [%s] 失败: %w", cfg.Tag, err)
	}
	return db, nil
}

// Open 按标签字母序批量校验并打开一组数据库连接池，保证“全成功或全回滚”：
//   - 先汇总全部配置校验与建连错误，启动一次即可看全所有问题；
//   - 若任一库打开失败，自动关闭本次已成功打开的全部连接池并清理登记，杜绝重试或单测泄漏连接。
func (m *Manager) Open(ctx context.Context, configs ...Config) error {
	if m == nil {
		return errors.New("数据库管理器未初始化")
	}
	if len(configs) == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	sorted := append([]Config(nil), configs...)
	slices.SortFunc(sorted, func(a, b Config) int {
		return strings.Compare(a.Tag, b.Tag)
	})

	var (
		errs     []error
		openedPG []*pgEntry
		openedCH []*chEntry
	)
	for _, cfg := range sorted {
		if err := cfg.Validate(); err != nil {
			errs = append(errs, err)
			continue
		}
		if !IsLoopbackHost(cfg.Host) {
			if cfg.Driver == "postgres" && (cfg.SSLMode == "" || cfg.SSLMode == "disable") {
				log.Warnf("数据库 [%s] 连接非本机地址且未开启 TLS，生产环境建议配置 DBSSLMode=require 或 verify-full", cfg.Tag)
			} else if cfg.Driver == "clickhouse" && !cfg.TLS {
				log.Warnf("数据库 [%s] 连接非本机地址且未开启 TLS，生产环境建议配置 DBTLS=true", cfg.Tag)
			}
		}
		log.Printf("连接数据库: [%s],[%s],[%s]", cfg.Tag, cfg.Driver, cfg.Name)

		switch cfg.Driver {
		case "postgres":
			pool, err := OpenPG(ctx, cfg)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			openedPG = append(openedPG, &pgEntry{cfg: cfg, pool: pool})
		case "clickhouse":
			db, err := OpenClickHouse(ctx, cfg)
			if err != nil {
				errs = append(errs, err)
				continue
			}
			openedCH = append(openedCH, &chEntry{cfg: cfg, db: db})
		}
	}

	if len(errs) > 0 {
		for _, e := range openedPG {
			e.pool.Close()
		}
		for _, e := range openedCH {
			_ = e.db.Close()
		}
		return errors.Join(errs...)
	}

	// 原子切入管理器；若存在同名旧连接，释放锁后再关闭旧连接
	var replacedPG []*pgEntry
	var replacedCH []*chEntry
	m.mu.Lock()
	if m.pg == nil {
		m.pg = make(map[string]*pgEntry)
	}
	if m.ch == nil {
		m.ch = make(map[string]*chEntry)
	}
	for _, e := range openedPG {
		if prev, ok := m.pg[e.cfg.Tag]; ok && prev != nil && prev.pool != nil {
			replacedPG = append(replacedPG, prev)
		}
		m.pg[e.cfg.Tag] = e
	}
	for _, e := range openedCH {
		if prev, ok := m.ch[e.cfg.Tag]; ok && prev != nil && prev.db != nil {
			replacedCH = append(replacedCH, prev)
		}
		m.ch[e.cfg.Tag] = e
	}
	m.rebuildSnapLocked()
	m.mu.Unlock()

	for _, e := range replacedPG {
		e.pool.Close()
	}
	for _, e := range replacedCH {
		_ = e.db.Close()
	}
	return nil
}

// MainPool 无锁零分配返回主 PostgreSQL 连接池（标签 "db1"）；未连接时返回 nil。
// 适用于每个 HTTP 请求构造上下文与健康探针等极高频热路径。
func (m *Manager) MainPool() *pgxpool.Pool {
	if m == nil {
		return nil
	}
	if s := m.snap.Load(); s != nil {
		return s.main
	}
	return nil
}

// LookupPG 无锁零分配按标签查找 PostgreSQL 连接池；不存在时返回 (nil, false) 而不构造 error 堆对象。
func (m *Manager) LookupPG(tag string) (*pgxpool.Pool, bool) {
	if m == nil || tag == "" {
		return nil, false
	}
	s := m.snap.Load()
	if s == nil {
		return nil, false
	}
	if tag == "db1" {
		return s.main, s.main != nil
	}
	if tag == "db2" {
		return s.db2, s.db2 != nil
	}
	pool, ok := s.pg[tag]
	return pool, ok && pool != nil
}

// Main 返回主 PostgreSQL 连接池（标签 "db1"）。
func (m *Manager) Main() (*pgxpool.Pool, error) {
	return m.PG("db1")
}

// PG 按标签返回 PostgreSQL 原生连接池 *pgxpool.Pool（热路径读取不可变原子快照，无锁零竞争）。
func (m *Manager) PG(tag string) (*pgxpool.Pool, error) {
	if m == nil {
		return nil, errors.New("数据库连接池无效")
	}
	if pool, ok := m.LookupPG(tag); ok {
		return pool, nil
	}
	return nil, fmt.Errorf("数据库[%s]未连接或已释放", tag)
}

// ClickHouse 按标签返回 ClickHouse 连接池 *sql.DB。
func (m *Manager) ClickHouse(tag string) (*sql.DB, error) {
	if m == nil {
		return nil, errors.New("数据库连接池无效")
	}
	m.mu.RLock()
	entry, ok := m.ch[tag]
	m.mu.RUnlock()
	if !ok || entry == nil || entry.db == nil {
		return nil, fmt.Errorf("ClickHouse[%s]未连接或已释放", tag)
	}
	return entry.db, nil
}

// RegisterPG 将外部或单测构造的 *pgxpool.Pool 注入指定标签（不关闭原有同标签池，由调用方管理其生命周期）。
func (m *Manager) RegisterPG(tag string, pool *pgxpool.Pool) {
	if m == nil || tag == "" {
		return
	}
	m.mu.Lock()
	if m.pg == nil {
		m.pg = make(map[string]*pgEntry)
	}
	m.pg[tag] = &pgEntry{cfg: Config{Tag: tag, Driver: "postgres"}, pool: pool}
	m.rebuildSnapLocked()
	m.mu.Unlock()
}

// UnregisterPG 从管理器移除指定标签的 PostgreSQL 登记（不自动 Close，供测试清理用）。
func (m *Manager) UnregisterPG(tag string) {
	if m == nil || tag == "" {
		return
	}
	m.mu.Lock()
	delete(m.pg, tag)
	m.rebuildSnapLocked()
	m.mu.Unlock()
}

// RegisterClickHouse 将外部或单测构造的 ClickHouse *sql.DB 注入指定标签。
func (m *Manager) RegisterClickHouse(tag string, db *sql.DB) {
	if m == nil || tag == "" {
		return
	}
	m.mu.Lock()
	if m.ch == nil {
		m.ch = make(map[string]*chEntry)
	}
	m.ch[tag] = &chEntry{cfg: Config{Tag: tag, Driver: "clickhouse"}, db: db}
	m.mu.Unlock()
}

// UnregisterClickHouse 从管理器移除指定标签的 ClickHouse 登记。
func (m *Manager) UnregisterClickHouse(tag string) {
	if m == nil || tag == "" {
		return
	}
	m.mu.Lock()
	delete(m.ch, tag)
	m.mu.Unlock()
}

// Ping 对管理器内所有已连接的 PostgreSQL 与 ClickHouse 实例执行健康探活（释放锁后执行网络 I/O）。
func (m *Manager) Ping(ctx context.Context) error {
	if m == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.RLock()
	pgSnap := make([]*pgEntry, 0, len(m.pg))
	for _, e := range m.pg {
		if e != nil && e.pool != nil {
			pgSnap = append(pgSnap, e)
		}
	}
	chSnap := make([]*chEntry, 0, len(m.ch))
	for _, e := range m.ch {
		if e != nil && e.db != nil {
			chSnap = append(chSnap, e)
		}
	}
	m.mu.RUnlock()

	var errs []error
	for _, e := range pgSnap {
		if err := e.pool.Ping(ctx); err != nil {
			errs = append(errs, fmt.Errorf("PostgreSQL[%s] 探活失败: %w", e.cfg.Tag, err))
		}
	}
	for _, e := range chSnap {
		if err := e.db.PingContext(ctx); err != nil {
			errs = append(errs, fmt.Errorf("ClickHouse[%s] 探活失败: %w", e.cfg.Tag, err))
		}
	}
	return errors.Join(errs...)
}

// Stats 返回全部已连接池的实时运行态统计快照。
func (m *Manager) Stats() map[string]PoolStats {
	out := make(map[string]PoolStats)
	if m == nil {
		return out
	}
	m.mu.RLock()
	pgSnap := make([]*pgEntry, 0, len(m.pg))
	for _, e := range m.pg {
		if e != nil && e.pool != nil {
			pgSnap = append(pgSnap, e)
		}
	}
	chSnap := make([]*chEntry, 0, len(m.ch))
	for _, e := range m.ch {
		if e != nil && e.db != nil {
			chSnap = append(chSnap, e)
		}
	}
	m.mu.RUnlock()

	for _, e := range pgSnap {
		st := e.pool.Stat()
		out[e.cfg.Tag] = PoolStats{
			Tag:                  e.cfg.Tag,
			Driver:               "postgres",
			MaxConns:             st.MaxConns(),
			TotalConns:           st.TotalConns(),
			AcquiredConns:        st.AcquiredConns(),
			IdleConns:            st.IdleConns(),
			AcquireCount:         st.AcquireCount(),
			EmptyAcquireCount:    st.EmptyAcquireCount(),
			CanceledAcquireCount: st.CanceledAcquireCount(),
			AcquireDurationMs:    st.AcquireDuration().Milliseconds(),
		}
	}
	for _, e := range chSnap {
		st := e.db.Stats()
		out[e.cfg.Tag] = PoolStats{
			Tag:               e.cfg.Tag,
			Driver:            "clickhouse",
			MaxConns:          int32(st.MaxOpenConnections),
			TotalConns:        int32(st.OpenConnections),
			AcquiredConns:     int32(st.InUse),
			IdleConns:         int32(st.Idle),
			EmptyAcquireCount: st.WaitCount,
			AcquireDurationMs: st.WaitDuration.Milliseconds(),
		}
	}
	return out
}

// Close 按确定顺序关闭管理器内全部 PostgreSQL 与 ClickHouse 连接池。
// 先摘除内部 map 引用再逐个释放连接，确保幂等与无持锁 I/O。
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	pgSnap := make([]*pgEntry, 0, len(m.pg))
	for _, e := range m.pg {
		if e != nil && e.pool != nil {
			pgSnap = append(pgSnap, e)
		}
	}
	chSnap := make([]*chEntry, 0, len(m.ch))
	for _, e := range m.ch {
		if e != nil && e.db != nil {
			chSnap = append(chSnap, e)
		}
	}
	m.pg = make(map[string]*pgEntry)
	m.ch = make(map[string]*chEntry)
	m.rebuildSnapLocked()
	m.mu.Unlock()

	slices.SortFunc(pgSnap, func(a, b *pgEntry) int { return strings.Compare(a.cfg.Tag, b.cfg.Tag) })
	slices.SortFunc(chSnap, func(a, b *chEntry) int { return strings.Compare(a.cfg.Tag, b.cfg.Tag) })

	var errs []error
	for _, e := range pgSnap {
		log.Printf("断开数据库: [%s],[%s],[%s]", e.cfg.Tag, e.cfg.Driver, e.cfg.Name)
		e.pool.Close()
	}
	for _, e := range chSnap {
		log.Printf("断开数据库: [%s],[%s],[%s]", e.cfg.Tag, e.cfg.Driver, e.cfg.Name)
		if err := e.db.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// -------------------------------------------------------------------------
// 零开销可选慢 SQL 追踪器（仅 SlowQueryThresholdMs > 0 时挂载）
// -------------------------------------------------------------------------

type slowTraceKey struct{}

type slowTraceMeta struct {
	start time.Time
	sql   string
}

type slowQueryTracer struct {
	tag       string
	threshold time.Duration
}

func (t *slowQueryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, slowTraceKey{}, slowTraceMeta{
		start: time.Now(),
		sql:   data.SQL,
	})
}

func (t *slowQueryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	meta, ok := ctx.Value(slowTraceKey{}).(slowTraceMeta)
	if !ok {
		return
	}
	elapsed := time.Since(meta.start)
	if elapsed < t.threshold {
		return
	}
	// 严禁记录 SQL 绑定参数，仅输出脱敏后的截断 SQL 骨架与耗时
	sqlText := strings.Join(strings.Fields(meta.sql), " ")
	if len(sqlText) > 512 {
		sqlText = sqlText[:512] + "..."
	}
	if data.Err != nil {
		log.Warnf("慢 SQL [%s] 耗时=%s err=%v sql=%s", t.tag, elapsed.Round(time.Millisecond), data.Err, sqlText)
		return
	}
	log.Warnf("慢 SQL [%s] 耗时=%s sql=%s", t.tag, elapsed.Round(time.Millisecond), sqlText)
}
