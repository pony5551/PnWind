package utils

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jmoiron/sqlx"
)

type qpRow struct {
	ID   int64  `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
}

type qpMockState struct {
	total   int64
	rows    [][]driver.Value
	queries []string
}

type qpConnector struct{ st *qpMockState }

func (c *qpConnector) Connect(context.Context) (driver.Conn, error) { return &qpConn{st: c.st}, nil }
func (c *qpConnector) Driver() driver.Driver                        { return qpDriver{} }

type qpDriver struct{}

func (qpDriver) Open(string) (driver.Conn, error) { return nil, errors.New("unused") }

type qpConn struct{ st *qpMockState }

func (c *qpConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *qpConn) Close() error                        { return nil }
func (c *qpConn) Begin() (driver.Tx, error)           { return nil, errors.New("unused") }

func (c *qpConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	c.st.queries = append(c.st.queries, query)
	if strings.Contains(strings.ToUpper(query), "COUNT(") {
		return &qpMockRows{cols: []string{"count"}, data: [][]driver.Value{{c.st.total}}}, nil
	}
	return &qpMockRows{cols: []string{"id", "name"}, data: c.st.rows}, nil
}

type qpMockRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *qpMockRows) Columns() []string { return r.cols }
func (r *qpMockRows) Close() error      { return nil }
func (r *qpMockRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func TestPageParamsNormalize(t *testing.T) {
	p, s, off := (PageParams{CurrentPage: 0, PageSize: 0}).Normalize()
	if p != 1 || s != 20 || off != 0 {
		t.Fatalf("默认分页归一化不对: page=%d size=%d offset=%d", p, s, off)
	}
	p, s, off = (PageParams{CurrentPage: 3, PageSize: 99999}).Normalize()
	if p != 3 || s != maxPageSize || off != 2*maxPageSize {
		t.Fatalf("超限分页归一化不对: page=%d size=%d offset=%d", p, s, off)
	}
}

func TestQueryPageEmptyShortCircuitAndNonEmpty(t *testing.T) {
	// 1. total == 0 时跳过列表查询且返回非 nil 空切片
	stEmpty := &qpMockState{total: 0}
	rawEmpty := sql.OpenDB(&qpConnector{st: stEmpty})
	t.Cleanup(func() { _ = rawEmpty.Close() })
	dbEmpty := sqlx.NewDb(rawEmpty, "postgres")

	inParams := map[string]any{"status": 1}
	resEmpty, err := QueryPage[qpRow](
		context.Background(), dbEmpty,
		"SELECT COUNT(*) FROM demo WHERE status = :status",
		"SELECT id, name FROM demo WHERE status = :status LIMIT :limit OFFSET :offset",
		inParams,
		PageParams{CurrentPage: 1, PageSize: 10},
	)
	if err != nil {
		t.Fatalf("空分页查询失败: %v", err)
	}
	if resEmpty.List == nil || len(resEmpty.List) != 0 || resEmpty.Total != 0 {
		t.Fatalf("空分页返回不符合预期: %+v", resEmpty)
	}
	if len(stEmpty.queries) != 1 {
		t.Fatalf("total=0 时应短路列表查询，期望 1 条 SQL，实际 %d", len(stEmpty.queries))
	}
	if _, mutated := inParams["limit"]; mutated {
		t.Fatal("QueryPage 不应修改调用方的 params map")
	}

	// 2. total > 0 时正确扫描数据
	stFull := &qpMockState{
		total: 2,
		rows: [][]driver.Value{
			{int64(1), "alice"},
			{int64(2), "bob"},
		},
	}
	rawFull := sql.OpenDB(&qpConnector{st: stFull})
	t.Cleanup(func() { _ = rawFull.Close() })
	dbFull := sqlx.NewDb(rawFull, "postgres")

	resFull, err := QueryPage[qpRow](
		context.Background(), dbFull,
		"SELECT COUNT(*) FROM demo WHERE status = :status",
		"SELECT id, name FROM demo WHERE status = :status LIMIT :limit OFFSET :offset",
		inParams,
		PageParams{CurrentPage: 1, PageSize: 10},
	)
	if err != nil {
		t.Fatalf("分页查询失败: %v", err)
	}
	if resFull.Total != 2 || len(resFull.List) != 2 || resFull.List[1].Name != "bob" {
		t.Fatalf("分页结果不符合预期: %+v", resFull)
	}
}
