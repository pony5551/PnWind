package pnmigrate

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestParseSourcesOrderingAndChecksumNormalization(t *testing.T) {
	fsWin := fstest.MapFS{
		"0010_second.sql":      {Data: []byte("SELECT 2;\r\n")},
		"0002_first.sql":       {Data: []byte("-- +pnmigrate no-transaction\r\nCREATE INDEX CONCURRENTLY idx_a ON t(a);\r\n")},
		"upgrade_manual.sql":   {Data: []byte("SELECT 99;")},
		"README.md":            {Data: []byte("# docs")},
		"nested/0001_skip.sql": {Data: []byte("SELECT 0;")},
	}
	fsUnix := fstest.MapFS{
		"0010_second.sql": {Data: []byte("SELECT 2;\n")},
		"0002_first.sql":  {Data: []byte("-- +pnmigrate no-transaction\nCREATE INDEX CONCURRENTLY idx_a ON t(a);\n")},
	}

	mWin, err := ParseSources([]Source{{Namespace: "demo", FS: fsWin}})
	if err != nil {
		t.Fatalf("ParseSources(win) 失败: %v", err)
	}
	mUnix, err := ParseSources([]Source{{Namespace: "demo", FS: fsUnix}})
	if err != nil {
		t.Fatalf("ParseSources(unix) 失败: %v", err)
	}

	if len(mWin) != 2 {
		t.Fatalf("期望仅解析 2 条数字版本迁移，实际 %d", len(mWin))
	}
	if mWin[0].Version != "0002" || !mWin[0].NoTx {
		t.Fatalf("首条迁移期望 0002 且 NoTx=true，实际 %+v", mWin[0])
	}
	if mWin[1].Version != "0010" || mWin[1].NoTx {
		t.Fatalf("次条迁移期望 0010 且 NoTx=false，实际 %+v", mWin[1])
	}
	if mWin[0].Checksum != mUnix[0].Checksum || mWin[1].Checksum != mUnix[1].Checksum {
		t.Fatalf("CRLF 与 LF 归一化后的校验和应一致")
	}
}

func TestParseSourcesRejectsBadNamespaceAndDuplicateVersion(t *testing.T) {
	if _, err := ParseSources([]Source{{Namespace: "BadNS", FS: fstest.MapFS{}}}); err == nil {
		t.Fatal("非法大写命名空间应返回错误")
	}
	dupFS := fstest.MapFS{
		"0001_a.sql": {Data: []byte("SELECT 1;")},
		"0001_b.sql": {Data: []byte("SELECT 2;")},
	}
	if _, err := ParseSources([]Source{{Namespace: "demo", FS: dupFS}}); err == nil {
		t.Fatal("同命名空间重复版本号应返回错误")
	}
}

// ---------- 内存 pgx 后端桩，用于离线验证 Up / Baseline / Status 与校验和冲突 ----------

type mockState struct {
	applied map[string]appliedRow
	execs   []string
}

type mockBackend struct{ st *mockState }

func (b *mockBackend) Acquire(context.Context) (dbSession, error) { return b, nil }
func (b *mockBackend) Release()                                   {}
func (b *mockBackend) Begin(context.Context) (pgx.Tx, error)      { return &mockTx{b: b}, nil }

func (b *mockBackend) Exec(_ context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	b.st.execs = append(b.st.execs, strings.TrimSpace(sql))
	if strings.Contains(sql, "INSERT INTO db_sys_migrations") && len(args) == 4 {
		ns := args[0].(string)
		ver := args[1].(string)
		name := args[2].(string)
		chk := args[3].(string)
		b.st.applied[migrationKey(ns, ver)] = appliedRow{
			Namespace: ns,
			Version:   ver,
			Name:      name,
			Checksum:  chk,
			AppliedAt: time.Now(),
		}
	}
	return pgconn.NewCommandTag("OK 1"), nil
}

func (b *mockBackend) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "FROM db_sys_migrations") {
		rows := make([]appliedRow, 0, len(b.st.applied))
		for _, r := range b.st.applied {
			rows = append(rows, r)
		}
		return &mockAppliedRows{rows: rows, idx: -1}, nil
	}
	return &mockAppliedRows{idx: -1}, nil
}

func (b *mockBackend) QueryRow(context.Context, string, ...any) pgx.Row {
	return mockErrRow{err: errors.New("unused")}
}

type mockTx struct{ b *mockBackend }

func (t *mockTx) Begin(context.Context) (pgx.Tx, error) { return t, nil }
func (t *mockTx) Commit(context.Context) error          { return nil }
func (t *mockTx) Rollback(context.Context) error        { return nil }
func (t *mockTx) CopyFrom(context.Context, pgx.Identifier, []string, pgx.CopyFromSource) (int64, error) {
	return 0, errors.New("unused")
}
func (t *mockTx) SendBatch(context.Context, *pgx.Batch) pgx.BatchResults { return nil }
func (t *mockTx) LargeObjects() pgx.LargeObjects                         { return pgx.LargeObjects{} }
func (t *mockTx) Prepare(context.Context, string, string) (*pgconn.StatementDescription, error) {
	return nil, errors.New("unused")
}
func (t *mockTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	return t.b.Exec(ctx, sql, args...)
}
func (t *mockTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	return t.b.Query(ctx, sql, args...)
}
func (t *mockTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	return t.b.QueryRow(ctx, sql, args...)
}
func (t *mockTx) Conn() *pgx.Conn { return nil }

type mockErrRow struct{ err error }

func (r mockErrRow) Scan(...any) error { return r.err }

type mockAppliedRows struct {
	rows []appliedRow
	idx  int
}

func (r *mockAppliedRows) Close()                        {}
func (r *mockAppliedRows) Err() error                    { return nil }
func (r *mockAppliedRows) CommandTag() pgconn.CommandTag { return pgconn.CommandTag{} }
func (r *mockAppliedRows) Conn() *pgx.Conn               { return nil }
func (r *mockAppliedRows) TypeMap() *pgtype.Map          { return nil }
func (r *mockAppliedRows) RawValues() [][]byte           { return nil }
func (r *mockAppliedRows) FieldDescriptions() []pgconn.FieldDescription {
	return []pgconn.FieldDescription{
		{Name: "namespace"},
		{Name: "version"},
		{Name: "name"},
		{Name: "checksum"},
		{Name: "applied_at"},
	}
}
func (r *mockAppliedRows) Next() bool {
	r.idx++
	return r.idx < len(r.rows)
}
func (r *mockAppliedRows) Scan(dest ...any) error {
	row := r.rows[r.idx]
	*(dest[0].(*string)) = row.Namespace
	*(dest[1].(*string)) = row.Version
	*(dest[2].(*string)) = row.Name
	*(dest[3].(*string)) = row.Checksum
	*(dest[4].(*time.Time)) = row.AppliedAt
	return nil
}
func (r *mockAppliedRows) Values() ([]any, error) {
	row := r.rows[r.idx]
	return []any{row.Namespace, row.Version, row.Name, row.Checksum, row.AppliedAt}, nil
}

func TestRunnerUpStatusAndChecksumMismatch(t *testing.T) {
	st := &mockState{applied: map[string]appliedRow{}}
	backend := &mockBackend{st: st}

	srcFS := fstest.MapFS{
		"0001_init.sql": {Data: []byte("CREATE TABLE t1 (id int);")},
		"0002_seed.sql": {Data: []byte("INSERT INTO t1 VALUES (1);")},
	}
	runner := newRunnerWithBackend(backend, Source{Namespace: "pnwind", FS: srcFS})

	applied, err := runner.Up(context.Background())
	if err != nil {
		t.Fatalf("首次 Up 失败: %v", err)
	}
	if len(applied) != 2 {
		t.Fatalf("期望执行 2 条迁移，实际 %d", len(applied))
	}

	// 二次 Up 应幂等跳过
	applied2, err := runner.Up(context.Background())
	if err != nil {
		t.Fatalf("二次 Up 失败: %v", err)
	}
	if len(applied2) != 0 {
		t.Fatalf("重复 Up 期望执行 0 条，实际 %d", len(applied2))
	}

	// 篡改脚本内容后 Up 必须阻断
	tamperedFS := fstest.MapFS{
		"0001_init.sql": {Data: []byte("CREATE TABLE t1 (id bigint);")},
		"0002_seed.sql": {Data: []byte("INSERT INTO t1 VALUES (1);")},
	}
	runnerTampered := newRunnerWithBackend(backend, Source{Namespace: "pnwind", FS: tamperedFS})
	if _, err := runnerTampered.Up(context.Background()); err == nil {
		t.Fatal("已应用迁移被篡改后应返回校验和冲突错误")
	}

	items, err := runnerTampered.Status(context.Background())
	if err != nil {
		t.Fatalf("Status 失败: %v", err)
	}
	if len(items) != 2 || !items[0].ChecksumMismatch || items[1].ChecksumMismatch {
		t.Fatalf("Status 校验和标记不符合预期: %+v", items)
	}
}

func TestRunnerBaselineSkipsSQLExecution(t *testing.T) {
	st := &mockState{applied: map[string]appliedRow{}}
	backend := &mockBackend{st: st}

	srcFS := fstest.MapFS{
		"0001_init.sql": {Data: []byte("CREATE TABLE should_not_exec (id int);")},
	}
	runner := newRunnerWithBackend(backend, Source{Namespace: "pnwind", FS: srcFS})
	recorded, err := runner.Baseline(context.Background())
	if err != nil {
		t.Fatalf("Baseline 失败: %v", err)
	}
	if len(recorded) != 1 {
		t.Fatalf("期望登记 1 条基线，实际 %d", len(recorded))
	}
	for _, q := range st.execs {
		if strings.Contains(q, "should_not_exec") {
			t.Fatalf("Baseline 不应执行迁移 SQL，实际执行了: %s", q)
		}
	}
}
