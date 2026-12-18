// 文件职责：原生 pgx/v5 统一执行接口（Querier / Batcher / DB）与极简泛型查询、事务及管道批处理原语。
//
// 设计原则：
//   - 管理后台标准 CRUD 使用 Select[T] / Get[T] / GetScalar[T] / Tx，写法精炼且类型安全；
//   - 高并发 API 热路径可直接操作 *pgxpool.Pool 原生 Query + Scan / SendBatch / CopyFrom，零包装阻力；
//   - database.DB 在生产中恒由 *pgxpool.Pool 原生满足，同时支持单测零依赖注入内存桩。
package database

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

const rollbackTimeout = 5 * time.Second

// Querier 统一抽象 *pgxpool.Pool、*pgxpool.Conn 与 pgx.Tx 的最小查询执行契约。
// 业务服务与数据权限、RBAC、会话吊销等辅助方法接收 Querier 后，可在普通查询与事务内无缝复用。
type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Batcher 统一抽象支持 pgx.Batch 管道批处理的连接池、连接与事务。
type Batcher interface {
	SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults
}

// DB 抽象 PostgreSQL 连接池的核心执行、事务与批量能力：
// 生产环境中恒由 *pgxpool.Pool 原生实现（零包装层、零额外分配）；
// 单元测试场景可直接注入轻量内存桩，无需启动真实数据库或维护伪 SQL 驱动。
// 若需访问底层连接池统计或独享连接（Stat / Acquire），可使用 pnctx.Pool() 或 app.GetMainDB()。
type DB interface {
	Querier
	Batcher
	Begin(ctx context.Context) (pgx.Tx, error)
	BeginTx(ctx context.Context, txOptions pgx.TxOptions) (pgx.Tx, error)
	CopyFrom(ctx context.Context, tableName pgx.Identifier, columnNames []string, rowSrc pgx.CopyFromSource) (int64, error)
}

// 编译期契约校验：确保原生 pgx 类型完整满足 Querier、Batcher 与 DB。
var (
	_ Querier = (*pgxpool.Pool)(nil)
	_ Querier = (*pgxpool.Conn)(nil)
	_ Querier = (pgx.Tx)(nil)

	_ Batcher = (*pgxpool.Pool)(nil)
	_ Batcher = (*pgxpool.Conn)(nil)
	_ Batcher = (pgx.Tx)(nil)

	_ DB = (*pgxpool.Pool)(nil)
)

func isNilDB(db any) bool {
	if db == nil {
		return true
	}
	if p, ok := db.(*pgxpool.Pool); ok && p == nil {
		return true
	}
	if c, ok := db.(*pgxpool.Conn); ok && c == nil {
		return true
	}
	return false
}

// Select 查询多行并按 db 标签（大小写/缺列宽松匹配）映射为 []T。
// 支持位置参数（$1, $2）或单个 pgx.NamedArgs（SQL 中写 @name）；无数据时保证返回非 nil 空切片 []T{}。
func Select[T any](ctx context.Context, q Querier, sql string, args ...any) ([]T, error) {
	if isNilDB(q) {
		return nil, errors.New("数据库连接未初始化")
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByNameLax[T])
	if err != nil {
		return nil, err
	}
	if items == nil {
		return make([]T, 0), nil
	}
	return items, nil
}

// Get 查询单行并按 db 标签映射为 T；查不到记录时返回 pgx.ErrNoRows。
func Get[T any](ctx context.Context, q Querier, sql string, args ...any) (T, error) {
	var zero T
	if isNilDB(q) {
		return zero, errors.New("数据库连接未初始化")
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return zero, err
	}
	return pgx.CollectOneRow(rows, pgx.RowToStructByNameLax[T])
}

// GetScalar 查询单行单列标量值（如 COUNT(*) / int64 / string / bool）；查不到时返回 pgx.ErrNoRows。
func GetScalar[T any](ctx context.Context, q Querier, sql string, args ...any) (T, error) {
	var v T
	if isNilDB(q) {
		return v, errors.New("数据库连接未初始化")
	}
	if err := q.QueryRow(ctx, sql, args...).Scan(&v); err != nil {
		return v, err
	}
	return v, nil
}

// SelectScalar 查询多行单列标量切片（如 SELECT id FROM ...）；无数据时保证返回非 nil 空切片 []T{}。
func SelectScalar[T any](ctx context.Context, q Querier, sql string, args ...any) ([]T, error) {
	if isNilDB(q) {
		return nil, errors.New("数据库连接未初始化")
	}
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowTo[T])
	if err != nil {
		return nil, err
	}
	if items == nil {
		return make([]T, 0), nil
	}
	return items, nil
}

// Tx 在默认隔离级别事务内执行 fn：fn 返回错误或 panic 时可靠回滚，成功时提交。
func Tx(ctx context.Context, db DB, fn func(tx pgx.Tx) error) error {
	return TxOptions(ctx, db, pgx.TxOptions{}, fn)
}

// ReadTx 在 REPEATABLE READ + READ ONLY 单一快照只读事务内执行 fn，适用于报表、对账与跨表一致性查询。
func ReadTx(ctx context.Context, db DB, fn func(tx pgx.Tx) error) error {
	return TxOptions(ctx, db, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	}, fn)
}

// TxOptions 使用自定义 pgx.TxOptions 执行事务。
// 当父 ctx 已被取消（例如客户端断连）时，回滚改用独立的短超时上下文，确保 ROLLBACK 正常发往服务端而不迫使连接池销毁健康连接。
func TxOptions(ctx context.Context, db DB, opts pgx.TxOptions, fn func(tx pgx.Tx) error) error {
	if isNilDB(db) {
		return errors.New("主数据库连接不可用")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	tx, err := db.BeginTx(ctx, opts)
	if err != nil {
		return fmt.Errorf("开启事务: %w", err)
	}

	safeRollback := func() error {
		rbCtx := ctx
		var cancel context.CancelFunc
		if ctx.Err() != nil {
			rbCtx, cancel = context.WithTimeout(context.Background(), rollbackTimeout)
			defer cancel()
		}
		if rbErr := tx.Rollback(rbCtx); rbErr != nil && !errors.Is(rbErr, pgx.ErrTxClosed) {
			return rbErr
		}
		return nil
	}

	defer func() {
		if r := recover(); r != nil {
			_ = safeRollback()
			panic(r)
		}
	}()

	if err := fn(tx); err != nil {
		if rbErr := safeRollback(); rbErr != nil {
			return errors.Join(err, fmt.Errorf("回滚事务: %w", rbErr))
		}
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("提交事务: %w", err)
	}
	return nil
}

// ExecBatch 通过 pgx.Batch 管道在单次网络往返内顺序执行全部语句，并完整读取结果与关闭 BatchResults 防连接泄漏。
func ExecBatch(ctx context.Context, b Batcher, batch *pgx.Batch) error {
	if isNilDB(b) {
		return errors.New("数据库连接未初始化")
	}
	if batch == nil || batch.Len() == 0 {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	br := b.SendBatch(ctx, batch)
	var firstErr error
	for i := 0; i < batch.Len(); i++ {
		if _, err := br.Exec(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	closeErr := br.Close()
	if firstErr != nil {
		return firstErr
	}
	return closeErr
}
