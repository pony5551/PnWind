package utils

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

type qpRow struct {
	ID   int64  `db:"id" json:"id"`
	Name string `db:"name" json:"name"`
}

type qpMockState struct {
	total   int64
	rows    []qpRow
	queries []string
}

type qpMockQuerier struct{ st *qpMockState }

func (q *qpMockQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (q *qpMockQuerier) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	q.st.queries = append(q.st.queries, sql)
	if strings.Contains(strings.ToUpper(sql), "COUNT(") {
		return &scopeMockInt64Rows{col: "count", vals: []int64{q.st.total}, idx: -1}, nil
	}
	return &qpMockRows{rows: q.st.rows, idx: -1}, nil
}

func (q *qpMockQuerier) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	rows, err := q.Query(ctx, sql, args...)
	if err != nil {
		return scopeMockErrRow{err: err}
	}
	return &scopeMockSingleRow{rows: rows}
}

type qpMockRows struct {
	rows []qpRow
	idx  int
}

func (r *qpMockRows) Close()                        {}
func (r *qpMockRows) Err() error                    { return nil }
func (r *qpMockRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *qpMockRows) Conn() *pgx.Conn               { return nil }
func (r *qpMockRows) TypeMap() *pgtype.Map          { return nil }
func (r *qpMockRows) RawValues() [][]byte           { return nil }
func (r *qpMockRows) FieldDescriptions() []pgconn.FieldDescription {
	return []pgconn.FieldDescription{
		{Name: "id"},
		{Name: "name"},
	}
}
func (r *qpMockRows) Next() bool {
	r.idx++
	return r.idx < len(r.rows)
}
func (r *qpMockRows) Scan(dest ...any) error {
	row := r.rows[r.idx]
	*(dest[0].(*int64)) = row.ID
	*(dest[1].(*string)) = row.Name
	return nil
}
func (r *qpMockRows) Values() ([]any, error) {
	row := r.rows[r.idx]
	return []any{row.ID, row.Name}, nil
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
	dbEmpty := &qpMockQuerier{st: stEmpty}

	inParams := map[string]any{"status": 1}
	resEmpty, err := QueryPage[qpRow](
		context.Background(), dbEmpty,
		"SELECT COUNT(*) FROM demo WHERE status = @status",
		"SELECT id, name FROM demo WHERE status = @status LIMIT @limit OFFSET @offset",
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
		rows: []qpRow{
			{ID: 1, Name: "alice"},
			{ID: 2, Name: "bob"},
		},
	}
	dbFull := &qpMockQuerier{st: stFull}

	resFull, err := QueryPage[qpRow](
		context.Background(), dbFull,
		"SELECT COUNT(*) FROM demo WHERE status = @status",
		"SELECT id, name FROM demo WHERE status = @status LIMIT @limit OFFSET @offset",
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
