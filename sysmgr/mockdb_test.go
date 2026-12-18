// 文件职责：为 sysmgr 单元测试提供零外部依赖、-race 安全的内存 pgx database.DB / pgx.Tx / pgx.Rows 桩。
package sysmgr

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type mockPgxDB struct {
	queryFn    func(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	execFn     func(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	onBegin    func()
	onCommit   func()
	onRollback func()
}

func (db *mockPgxDB) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if db.queryFn != nil {
		return db.queryFn(ctx, sql, args...)
	}
	return newMockRows([]string{"v"}), nil
}

func (db *mockPgxDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	rows, err := db.Query(ctx, sql, args...)
	if err != nil {
		return mockPgxErrRow{err: err}
	}
	return &mockPgxSingleRow{rows: rows}
}

func (db *mockPgxDB) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if db.execFn != nil {
		return db.execFn(ctx, sql, args...)
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

func (db *mockPgxDB) Begin(ctx context.Context) (pgx.Tx, error) {
	return db.BeginTx(ctx, pgx.TxOptions{})
}

func (db *mockPgxDB) BeginTx(context.Context, pgx.TxOptions) (pgx.Tx, error) {
	if db.onBegin != nil {
		db.onBegin()
	}
	return &mockPgxTx{db: db}, nil
}

func (db *mockPgxDB) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (db *mockPgxDB) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}

type mockPgxTx struct{ db *mockPgxDB }

func (t *mockPgxTx) Begin(context.Context) (pgx.Tx, error)                  { return t, nil }
func (t *mockPgxTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (t *mockPgxTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (t *mockPgxTx) Conn() *pgx.Conn                                        { return nil }
func (t *mockPgxTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}
func (t *mockPgxTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("unused")
}
func (t *mockPgxTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.db.Exec(ctx, sql, args...)
}
func (t *mockPgxTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.db.Query(ctx, sql, args...)
}
func (t *mockPgxTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return t.db.QueryRow(ctx, sql, args...)
}
func (t *mockPgxTx) Commit(context.Context) error {
	if t.db.onCommit != nil {
		t.db.onCommit()
	}
	return nil
}
func (t *mockPgxTx) Rollback(context.Context) error {
	if t.db.onRollback != nil {
		t.db.onRollback()
	}
	return nil
}

type mockPgxErrRow struct{ err error }

func (r mockPgxErrRow) Scan(...any) error { return r.err }

type mockPgxSingleRow struct{ rows pgx.Rows }

func (r *mockPgxSingleRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

type mockPgxRows struct {
	cols []string
	data [][]any
	idx  int
}

func newMockRows(cols []string, data ...[]any) *mockPgxRows {
	return &mockPgxRows{cols: cols, data: data, idx: -1}
}

func (r *mockPgxRows) Close()                        {}
func (r *mockPgxRows) Err() error                    { return nil }
func (r *mockPgxRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *mockPgxRows) Conn() *pgx.Conn               { return nil }
func (r *mockPgxRows) TypeMap() *pgtype.Map          { return nil }
func (r *mockPgxRows) RawValues() [][]byte           { return nil }
func (r *mockPgxRows) FieldDescriptions() []pgconn.FieldDescription {
	fds := make([]pgconn.FieldDescription, len(r.cols))
	for i, c := range r.cols {
		fds[i] = pgconn.FieldDescription{Name: c}
	}
	return fds
}
func (r *mockPgxRows) Next() bool {
	r.idx++
	return r.idx < len(r.data)
}
func (r *mockPgxRows) Scan(dest ...any) error {
	row := r.data[r.idx]
	for i, d := range dest {
		if i >= len(row) || row[i] == nil {
			continue
		}
		if err := assignMockVal(d, row[i]); err != nil {
			return err
		}
	}
	return nil
}
func (r *mockPgxRows) Values() ([]any, error) { return r.data[r.idx], nil }

func assignMockVal(dst any, val any) error {
	rv := reflect.ValueOf(dst)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return fmt.Errorf("mock scan dest must be pointer, got %T", dst)
	}
	elem := rv.Elem()
	// 兼容存量单测用 PostgreSQL 数组字面量 "{a,b}" 构造 []string 列
	if s, ok := val.(string); ok && elem.Kind() == reflect.Slice && elem.Type().Elem().Kind() == reflect.String {
		trimmed := strings.TrimSpace(s)
		if strings.HasPrefix(trimmed, "{") && strings.HasSuffix(trimmed, "}") {
			inner := trimmed[1 : len(trimmed)-1]
			if inner == "" {
				elem.Set(reflect.ValueOf([]string{}))
			} else {
				elem.Set(reflect.ValueOf(strings.Split(inner, ",")))
			}
			return nil
		}
	}
	vv := reflect.ValueOf(val)
	if vv.Type().AssignableTo(elem.Type()) {
		elem.Set(vv)
		return nil
	}
	if elem.Kind() == reflect.Pointer && vv.Type().AssignableTo(elem.Type().Elem()) {
		ptr := reflect.New(elem.Type().Elem())
		ptr.Elem().Set(vv)
		elem.Set(ptr)
		return nil
	}
	if vv.Type().ConvertibleTo(elem.Type()) {
		elem.Set(vv.Convert(elem.Type()))
		return nil
	}
	return fmt.Errorf("mock scan cannot assign %T to %T", val, dst)
}
