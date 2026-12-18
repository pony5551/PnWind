package utils

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
)

type scopeMockState struct {
	mu       sync.Mutex
	deptID   int64
	subtree  []int64
	cteCalls atomic.Int32
}

type scopeMockDriver struct{ state *scopeMockState }

func (d *scopeMockDriver) Open(string) (driver.Conn, error) {
	return &scopeMockConn{state: d.state}, nil
}

type scopeMockConn struct{ state *scopeMockState }

func (c *scopeMockConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *scopeMockConn) Close() error                        { return nil }
func (c *scopeMockConn) Begin() (driver.Tx, error)           { return &scopeMockTx{}, nil }
func (c *scopeMockConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return &scopeMockTx{}, nil
}

func (c *scopeMockConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.state.mu.Lock()
	defer c.state.mu.Unlock()
	if strings.Contains(query, "SELECT dept_id FROM db_sys_admin") {
		return &scopeMockRows{cols: []string{"dept_id"}, rows: [][]driver.Value{{c.state.deptID}}}, nil
	}
	if strings.Contains(query, "WITH RECURSIVE sub") {
		c.state.cteCalls.Add(1)
		rows := make([][]driver.Value, len(c.state.subtree))
		for i, id := range c.state.subtree {
			rows[i] = []driver.Value{id}
		}
		return &scopeMockRows{cols: []string{"id"}, rows: rows}, nil
	}
	return &scopeMockRows{cols: []string{"id"}}, nil
}

type scopeMockTx struct{}

func (t *scopeMockTx) Commit() error   { return nil }
func (t *scopeMockTx) Rollback() error { return nil }

type scopeMockRows struct {
	cols []string
	rows [][]driver.Value
	idx  int
}

func (r *scopeMockRows) Columns() []string { return r.cols }
func (r *scopeMockRows) Close() error      { return nil }
func (r *scopeMockRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.rows) {
		return io.EOF
	}
	copy(dest, r.rows[r.idx])
	r.idx++
	return nil
}

var scopeMockDriverSeq atomic.Int64

func TestResolveAdminScopeSubtreeCache(t *testing.T) {
	prev := cache.Default()
	cache.SetDefault(cache.NewMemoryStore(64))
	t.Cleanup(func() { cache.SetDefault(prev) })

	st := &scopeMockState{deptID: 10, subtree: []int64{10, 11, 12}}
	drvName := "pnwind_scope_mock_" + string(rune('a'+scopeMockDriverSeq.Add(1)))
	sql.Register(drvName, &scopeMockDriver{state: st})
	rawDB, err := sql.Open(drvName, "")
	if err != nil {
		t.Fatalf("打开 mock db 失败: %v", err)
	}
	defer rawDB.Close()
	db := sqlx.NewDb(rawDB, "pgx")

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
	tx, err := db.BeginTxx(ctx, nil)
	if err != nil {
		t.Fatalf("BeginTxx 失败: %v", err)
	}
	sTx, err := ResolveAdminScope(ctx, tx, pnctx)
	_ = tx.Rollback()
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
