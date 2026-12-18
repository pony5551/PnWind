// Package pnmigrate 提供按命名空间隔离的 PostgreSQL SQL 迁移引擎。
//
// 设计原则：
//   - 底座（namespace="pnwind"）与外部业务模块各自通过 embed.FS 注册迁移源，版本号仅在命名空间内有序，互不干扰。
//   - 所有迁移记录保存在 db_sys_migrations(namespace, version, name, checksum, applied_at)。
//   - Up 与 Baseline 均在专用连接上持 PostgreSQL 咨询锁（pg_advisory_lock），多实例并发启动安全。
//   - 校验和统一将 CRLF 归一化为 LF 后计算 SHA-256，保证 Windows / Linux / macOS 三平台校验结果一致。
//   - 默认每个脚本在独立事务内执行并设置 SET LOCAL lock_timeout；文件首行写 "-- +pnmigrate no-transaction" 时在事务外执行（适用于 CREATE INDEX CONCURRENTLY 等语句）。
package pnmigrate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// advisoryLockID 是 PnWind 迁移引擎专用的 64 位 PostgreSQL 咨询锁键（ASCII "PnWindMi"）。
	advisoryLockID int64 = 0x506e57696e644d69

	defaultLockTimeout = 10 * time.Second
	noTxDirective      = "-- +pnmigrate no-transaction"
)

var (
	namespaceRe = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,63}$`)
	// 仅识别 <纯数字版本>_<名称>.sql 文件（如 0001_create_tables.sql），自动忽略 README.md 与手工升级脚本 upgrade_*.sql。
	migrationFileRe = regexp.MustCompile(`^([0-9]+)_([A-Za-z0-9][A-Za-z0-9._-]*)\.sql$`)
)

// Source 描述一个命名空间的 SQL 迁移来源。
type Source struct {
	Namespace string // 命名空间（如 "pnwind"、"orders"），须匹配 ^[a-z][a-z0-9_-]{0,63}$
	FS        fs.FS  // 嵌入或本地文件系统
	Dir       string // FS 内的子目录路径，留空或 "." 表示根目录
}

// Migration 表示解析完成的一条待执行或已记录的迁移脚本。
type Migration struct {
	Namespace string
	Version   string
	Name      string
	Checksum  string
	SQL       string
	NoTx      bool
}

// StatusItem 表示某条迁移脚本在目标库中的状态快照。
type StatusItem struct {
	Namespace        string     `json:"namespace"`
	Version          string     `json:"version"`
	Name             string     `json:"name"`
	Checksum         string     `json:"checksum"`
	Applied          bool       `json:"applied"`
	AppliedAt        *time.Time `json:"applied_at,omitempty"`
	ChecksumMismatch bool       `json:"checksum_mismatch"`
}

type appliedRow struct {
	Namespace string    `db:"namespace"`
	Version   string    `db:"version"`
	Name      string    `db:"name"`
	Checksum  string    `db:"checksum"`
	AppliedAt time.Time `db:"applied_at"`
}

// dbSession / dbBackend 为内部最小数据库抽象，生产环境固定由 *pgxpool.Pool 适配实现，
// 仅用于使单测可在无真实 PostgreSQL 环境下离线覆盖 Up / Baseline / Status / 校验和阻断链路。
type dbSession interface {
	database.Querier
	Begin(ctx context.Context) (pgx.Tx, error)
	Release()
}

type dbBackend interface {
	database.Querier
	Acquire(ctx context.Context) (dbSession, error)
}

type pgxPoolBackend struct {
	*pgxpool.Pool
}

func (b pgxPoolBackend) Acquire(ctx context.Context) (dbSession, error) {
	return b.Pool.Acquire(ctx)
}

// Runner 负责对指定 PostgreSQL 连接池执行迁移检查、升级与基线登记。
type Runner struct {
	db          dbBackend
	sources     []Source
	LockTimeout time.Duration // 单条迁移事务的 lock_timeout，默认 10s
}

// NewRunner 创建迁移执行器。sources 可后续通过 AddSource 继续追加。
func NewRunner(db *pgxpool.Pool, sources ...Source) *Runner {
	var backend dbBackend
	if db != nil {
		backend = pgxPoolBackend{Pool: db}
	}
	return newRunnerWithBackend(backend, sources...)
}

func newRunnerWithBackend(db dbBackend, sources ...Source) *Runner {
	r := &Runner{
		db:          db,
		LockTimeout: defaultLockTimeout,
	}
	r.sources = append(r.sources, sources...)
	return r
}

// AddSource 追加一个或多个命名空间迁移源。
func (r *Runner) AddSource(sources ...Source) *Runner {
	r.sources = append(r.sources, sources...)
	return r
}

// ParseSources 读取并校验全部迁移源，返回按“源注册顺序 → 版本数值升序”排列的迁移清单。
func ParseSources(sources []Source) ([]Migration, error) {
	var all []Migration
	seenNS := make(map[string]map[string]string)

	for _, src := range sources {
		ns := strings.TrimSpace(src.Namespace)
		if !namespaceRe.MatchString(ns) {
			return nil, fmt.Errorf("pnmigrate: 非法命名空间 %q（须以小写字母开头，仅含小写字母/数字/_/-）", src.Namespace)
		}
		if src.FS == nil {
			return nil, fmt.Errorf("pnmigrate: 命名空间 %q 的 FS 为空", ns)
		}
		dir := strings.TrimSpace(src.Dir)
		if dir == "" {
			dir = "."
		}
		entries, err := fs.ReadDir(src.FS, dir)
		if err != nil {
			return nil, fmt.Errorf("pnmigrate: 读取命名空间 %q 目录 %q 失败: %w", ns, dir, err)
		}

		if seenNS[ns] == nil {
			seenNS[ns] = make(map[string]string)
		}
		var batch []Migration
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			m := migrationFileRe.FindStringSubmatch(entry.Name())
			if m == nil {
				continue
			}
			ver, name := m[1], m[2]
			if prev, dup := seenNS[ns][ver]; dup {
				return nil, fmt.Errorf("pnmigrate: 命名空间 %q 版本号 %q 冲突（%s 与 %s）", ns, ver, prev, entry.Name())
			}
			seenNS[ns][ver] = entry.Name()

			filePath := entry.Name()
			if dir != "." {
				filePath = path.Join(dir, entry.Name())
			}
			raw, err := fs.ReadFile(src.FS, filePath)
			if err != nil {
				return nil, fmt.Errorf("pnmigrate: 读取迁移文件 %s/%s 失败: %w", ns, entry.Name(), err)
			}
			sqlText := normalizeSQL(string(raw))
			if strings.TrimSpace(sqlText) == "" {
				return nil, fmt.Errorf("pnmigrate: 迁移文件 %s/%s 内容为空", ns, entry.Name())
			}
			batch = append(batch, Migration{
				Namespace: ns,
				Version:   ver,
				Name:      name,
				Checksum:  computeChecksum(sqlText),
				SQL:       sqlText,
				NoTx:      hasNoTxDirective(sqlText),
			})
		}
		sort.Slice(batch, func(i, j int) bool {
			return compareVersion(batch[i].Version, batch[j].Version) < 0
		})
		all = append(all, batch...)
	}
	return all, nil
}

// Status 查看所有已注册迁移在数据库中的执行状态与校验和匹配情况（不写库、不持排他锁）。
func (r *Runner) Status(ctx context.Context) ([]StatusItem, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("pnmigrate: 数据库连接为空")
	}
	migrations, err := ParseSources(r.sources)
	if err != nil {
		return nil, err
	}
	if err := ensureTable(ctx, r.db); err != nil {
		return nil, err
	}
	applied, err := loadApplied(ctx, r.db)
	if err != nil {
		return nil, err
	}

	items := make([]StatusItem, 0, len(migrations))
	for _, m := range migrations {
		item := StatusItem{
			Namespace: m.Namespace,
			Version:   m.Version,
			Name:      m.Name,
			Checksum:  m.Checksum,
		}
		if row, ok := applied[migrationKey(m.Namespace, m.Version)]; ok {
			t := row.AppliedAt
			item.Applied = true
			item.AppliedAt = &t
			item.ChecksumMismatch = row.Checksum != m.Checksum
		}
		items = append(items, item)
	}
	return items, nil
}

// Up 获取 PostgreSQL 咨询锁，校验所有已执行迁移的校验和，并按序执行全部未执行迁移。
func (r *Runner) Up(ctx context.Context) ([]Migration, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("pnmigrate: 数据库连接为空")
	}
	migrations, err := ParseSources(r.sources)
	if err != nil {
		return nil, err
	}
	if len(migrations) == 0 {
		return nil, nil
	}

	var executed []Migration
	err = r.withAdvisoryLock(ctx, func(conn dbSession) error {
		if err := ensureTable(ctx, conn); err != nil {
			return err
		}
		applied, err := loadApplied(ctx, conn)
		if err != nil {
			return err
		}
		// 第一遍：严格核对已执行迁移的校验和，避免在脏状态上继续迁移
		for _, m := range migrations {
			if row, ok := applied[migrationKey(m.Namespace, m.Version)]; ok {
				if row.Checksum != m.Checksum {
					return fmt.Errorf("pnmigrate: 迁移 %s/%s (%s) 校验和不一致（库内 %s != 当前 %s）",
						m.Namespace, m.Version, m.Name, row.Checksum, m.Checksum)
				}
			}
		}
		// 第二遍：按顺序执行尚未应用的迁移
		for _, m := range migrations {
			if _, ok := applied[migrationKey(m.Namespace, m.Version)]; ok {
				continue
			}
			if err := r.applyOne(ctx, conn, m); err != nil {
				return err
			}
			executed = append(executed, m)
			log.Printf("pnmigrate: 已应用迁移 [%s] %s_%s", m.Namespace, m.Version, m.Name)
		}
		return nil
	})
	return executed, err
}

// Baseline 将所有未登记的迁移直接写入 db_sys_migrations 而不执行 SQL。
// 适用于已通过手工脚本建过表的存量数据库平滑接入 pnmigrate 体系。
func (r *Runner) Baseline(ctx context.Context) ([]Migration, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("pnmigrate: 数据库连接为空")
	}
	migrations, err := ParseSources(r.sources)
	if err != nil {
		return nil, err
	}
	if len(migrations) == 0 {
		return nil, nil
	}

	var recorded []Migration
	err = r.withAdvisoryLock(ctx, func(conn dbSession) error {
		if err := ensureTable(ctx, conn); err != nil {
			return err
		}
		applied, err := loadApplied(ctx, conn)
		if err != nil {
			return err
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return fmt.Errorf("pnmigrate: 开启基线事务失败: %w", err)
		}
		defer func() {
			if tx != nil {
				_ = tx.Rollback(context.Background())
			}
		}()
		for _, m := range migrations {
			if _, ok := applied[migrationKey(m.Namespace, m.Version)]; ok {
				continue
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO db_sys_migrations (namespace, version, name, checksum) VALUES ($1, $2, $3, $4)`,
				m.Namespace, m.Version, m.Name, m.Checksum); err != nil {
				return fmt.Errorf("pnmigrate: 登记基线 %s/%s 失败: %w", m.Namespace, m.Version, err)
			}
			recorded = append(recorded, m)
		}
		if err := tx.Commit(ctx); err != nil {
			return fmt.Errorf("pnmigrate: 提交基线事务失败: %w", err)
		}
		tx = nil
		return nil
	})
	return recorded, err
}

func (r *Runner) applyOne(ctx context.Context, conn dbSession, m Migration) error {
	lockMs := r.lockTimeout().Milliseconds()
	if m.NoTx {
		if _, err := conn.Exec(ctx, m.SQL); err != nil {
			return fmt.Errorf("pnmigrate: 执行无事务迁移 %s/%s_%s 失败: %w", m.Namespace, m.Version, m.Name, err)
		}
		if _, err := conn.Exec(ctx,
			`INSERT INTO db_sys_migrations (namespace, version, name, checksum) VALUES ($1, $2, $3, $4)`,
			m.Namespace, m.Version, m.Name, m.Checksum); err != nil {
			return fmt.Errorf("pnmigrate: 记录无事务迁移 %s/%s_%s 失败: %w", m.Namespace, m.Version, m.Name, err)
		}
		return nil
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("pnmigrate: 开启迁移事务 %s/%s_%s 失败: %w", m.Namespace, m.Version, m.Name, err)
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback(context.Background())
		}
	}()

	if lockMs > 0 {
		if _, err := tx.Exec(ctx, fmt.Sprintf("SET LOCAL lock_timeout = '%dms'", lockMs)); err != nil {
			return fmt.Errorf("pnmigrate: 设置 lock_timeout 失败: %w", err)
		}
	}
	// 无参数调用 tx.Exec 自动走 pgx Simple Query Protocol，原生支持多语句迁移脚本
	if _, err := tx.Exec(ctx, m.SQL); err != nil {
		return fmt.Errorf("pnmigrate: 执行迁移 %s/%s_%s 失败: %w", m.Namespace, m.Version, m.Name, err)
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO db_sys_migrations (namespace, version, name, checksum) VALUES ($1, $2, $3, $4)`,
		m.Namespace, m.Version, m.Name, m.Checksum); err != nil {
		return fmt.Errorf("pnmigrate: 记录迁移 %s/%s_%s 失败: %w", m.Namespace, m.Version, m.Name, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("pnmigrate: 提交迁移 %s/%s_%s 失败: %w", m.Namespace, m.Version, m.Name, err)
	}
	tx = nil
	return nil
}

func (r *Runner) lockTimeout() time.Duration {
	if r != nil && r.LockTimeout > 0 {
		return r.LockTimeout
	}
	return defaultLockTimeout
}

// withAdvisoryLock 在同一物理连接上获取并释放 PostgreSQL 会话级咨询锁，确保 unlock 命中同一后端会话。
func (r *Runner) withAdvisoryLock(ctx context.Context, fn func(conn dbSession) error) error {
	conn, err := r.db.Acquire(ctx)
	if err != nil {
		return fmt.Errorf("pnmigrate: 获取数据库连接失败: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", advisoryLockID); err != nil {
		return fmt.Errorf("pnmigrate: 获取迁移咨询锁失败: %w", err)
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", advisoryLockID)
	}()
	return fn(conn)
}

func ensureTable(ctx context.Context, q database.Querier) error {
	_, err := q.Exec(ctx, `
CREATE TABLE IF NOT EXISTS db_sys_migrations (
	namespace  varchar(64)  NOT NULL,
	version    varchar(64)  NOT NULL,
	name       varchar(255) NOT NULL,
	checksum   varchar(64)  NOT NULL,
	applied_at timestamptz  NOT NULL DEFAULT CURRENT_TIMESTAMP,
	PRIMARY KEY (namespace, version)
)`)
	if err != nil {
		return fmt.Errorf("pnmigrate: 初始化 db_sys_migrations 失败: %w", err)
	}
	return nil
}

func loadApplied(ctx context.Context, q database.Querier) (map[string]appliedRow, error) {
	rows, err := database.Select[appliedRow](ctx, q, `SELECT namespace, version, name, checksum, applied_at FROM db_sys_migrations ORDER BY namespace, version`)
	if err != nil {
		return nil, fmt.Errorf("pnmigrate: 读取已应用迁移列表失败: %w", err)
	}
	out := make(map[string]appliedRow, len(rows))
	for _, row := range rows {
		out[migrationKey(row.Namespace, row.Version)] = row
	}
	return out, nil
}

func migrationKey(ns, ver string) string {
	return ns + ":" + ver
}

func normalizeSQL(s string) string {
	s = strings.TrimPrefix(s, "\uFEFF") // 去除 UTF-8 BOM
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func computeChecksum(normalizedSQL string) string {
	sum := sha256.Sum256([]byte(normalizedSQL))
	return hex.EncodeToString(sum[:])
}

func hasNoTxDirective(normalizedSQL string) bool {
	firstLine, _, _ := strings.Cut(normalizedSQL, "\n")
	return strings.EqualFold(strings.TrimSpace(firstLine), noTxDirective)
}

func compareVersion(a, b string) int {
	na, errA := strconv.ParseUint(a, 10, 64)
	nb, errB := strconv.ParseUint(b, 10, 64)
	if errA == nil && errB == nil && na != nb {
		if na < nb {
			return -1
		}
		return 1
	}
	return strings.Compare(a, b)
}
