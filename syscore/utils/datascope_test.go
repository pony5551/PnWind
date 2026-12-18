package utils

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/models"
)

type scopeMockState struct {
	mu       sync.Mutex
	deptID   int64
	subtree  []int64
	cteCalls atomic.Int32
}

type scopeMockQuerier struct{ state *scopeMockState }

func (q *scopeMockQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (q *scopeMockQuerier) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	q.state.mu.Lock()
	defer q.state.mu.Unlock()
	if strings.Contains(sql, "SELECT dept_id FROM db_sys_admin") {
		return &scopeMockInt64Rows{col: "dept_id", vals: []int64{q.state.deptID}, idx: -1}, nil
	}
	if strings.Contains(sql, "WITH RECURSIVE sub") {
		q.state.cteCalls.Add(1)
		cp := append([]int64(nil), q.state.subtree...)
		return &scopeMockInt64Rows{col: "id", vals: cp, idx: -1}, nil
	}
	return &scopeMockInt64Rows{col: "id", idx: -1}, nil
}

func (q *scopeMockQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return scopeMockErrRow{err: err}
	}
	return &scopeMockSingleRow{rows: rows}
}

// scopeMockTx 显式实现 pgx.Tx，验证事务内调用 ResolveAdminScope 自动绕过缓存实时查库。
type scopeMockTx struct{ *scopeMockQuerier }

func (t *scopeMockTx) Begin(context.Context) (pgx.Tx, error)                  { return t, nil }
func (t *scopeMockTx) Commit(context.Context) error                           { return nil }
func (t *scopeMockTx) Rollback(context.Context) error                         { return nil }
func (t *scopeMockTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (t *scopeMockTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (t *scopeMockTx) Conn() *pgx.Conn                                        { return nil }
func (t *scopeMockTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}
func (t *scopeMockTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("unused")
}

type scopeMockErrRow struct{ err error }

func (r scopeMockErrRow) Scan(...any) error { return r.err }

type scopeMockSingleRow struct{ rows pgx.Rows }

func (r *scopeMockSingleRow) Scan(dest ...any) error {
	defer r.rows.Close()
	if !r.rows.Next() {
		return pgx.ErrNoRows
	}
	return r.rows.Scan(dest...)
}

type scopeMockInt64Rows struct {
	col  string
	vals []int64
	idx  int
}

func (r *scopeMockInt64Rows) Close()                        {}
func (r *scopeMockInt64Rows) Err() error                    { return nil }
func (r *scopeMockInt64Rows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *scopeMockInt64Rows) Conn() *pgx.Conn               { return nil }
func (r *scopeMockInt64Rows) TypeMap() *pgtype.Map          { return nil }
func (r *scopeMockInt64Rows) RawValues() [][]byte           { return nil }
func (r *scopeMockInt64Rows) FieldDescriptions() []pgconn.FieldDescription {
	return []pgconn.FieldDescription{{Name: r.col}}
}
func (r *scopeMockInt64Rows) Next() bool {
	r.idx++
	return r.idx < len(r.vals)
}
func (r *scopeMockInt64Rows) Scan(dest ...any) error {
	*(dest[0].(*int64)) = r.vals[r.idx]
	return nil
}
func (r *scopeMockInt64Rows) Values() ([]any, error) {
	return []any{r.vals[r.idx]}, nil
}

func TestResolveAdminScopeSubtreeCache(t *testing.T) {
	prev := cache.Default()
	cache.SetDefault(cache.NewMemoryStore(64))
	t.Cleanup(func() { cache.SetDefault(prev) })

	st := &scopeMockState{deptID: 10, subtree: []int64{10, 11, 12}}
	db := &scopeMockQuerier{state: st}

	pnctx := &pncontext.PnContext{
		TokenList: &models.SysTokenList{
			UserType: models.UserTypeAdmin,
			UserId:   "mgr_1",
		},
	}

	ctx := context.Background()
	// 1. 首次查询：穿透到 CTE，写入缓存
	s1, err := ResolveAdminScope(ctx, db, pnctx)
	if err != nil || len(s1.AllowedDeptIDs) != 3 || st.cteCalls.Load() != 1 {
		t.Fatalf("首次查询异常: s1=%+v err=%v cte=%d", s1, err, st.cteCalls.Load())
	}

	// 2. 二次查询：命中缓存，不再执行 CTE
	s2, err := ResolveAdminScope(ctx, db, pnctx)
	if err != nil || len(s2.AllowedDeptIDs) != 3 || st.cteCalls.Load() != 1 {
		t.Fatalf("二次查询应命中缓存: s2=%+v err=%v cte=%d", s2, err, st.cteCalls.Load())
	}

	// 3. 事务内查询：绕过读缓存实时查库，确保事务快照一致
	tx := &scopeMockTx{scopeMockQuerier: db}
	sTx, err := ResolveAdminScope(ctx, tx, pnctx)
	if err != nil || len(sTx.AllowedDeptIDs) != 3 || st.cteCalls.Load() != 2 {
		t.Fatalf("事务内应实时查库: sTx=%+v err=%v cte=%d", sTx, err, st.cteCalls.Load())
	}

	// 4. 部门变更后失效缓存：下次查询重新加载最新子树
	st.mu.Lock()
	st.subtree = []int64{10, 11, 12, 13}
	st.mu.Unlock()
	InvalidateDeptScopeCache(ctx)

	s3, err := ResolveAdminScope(ctx, db, pnctx)
	if err != nil || len(s3.AllowedDeptIDs) != 4 || st.cteCalls.Load() != 3 {
		t.Fatalf("失效后应重载新子树: s3=%+v err=%v cte=%d", s3, err, st.cteCalls.Load())
	}
}
