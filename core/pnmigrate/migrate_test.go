package pnmigrate

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jmoiron/sqlx"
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

// ---------- 内存驱动桩，用于离线验证 Up / Baseline / Status 与校验和冲突 ----------

type mockState struct {
	applied map[string]appliedRow
	execs   []string
}

type mockConnector struct{ st *mockState }

func (c *mockConnector) Connect(context.Context) (driver.Conn, error) {
	return &mockConn{st: c.st}, nil
}
func (c *mockConnector) Driver() driver.Driver { return mockDriver{} }

type mockDriver struct{}

func (mockDriver) Open(string) (driver.Conn, error) { return nil, errors.New("unused") }

type mockConn struct{ st *mockState }

func (c *mockConn) Prepare(string) (driver.Stmt, error) { return nil, errors.New("unused") }
func (c *mockConn) Close() error                        { return nil }
func (c *mockConn) Begin() (driver.Tx, error)           { return mockTx{}, nil }
func (c *mockConn) BeginTx(context.Context, driver.TxOptions) (driver.Tx, error) {
	return mockTx{}, nil
}

func (c *mockConn) ExecContext(_ context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	c.st.execs = append(c.st.execs, strings.TrimSpace(query))
	if strings.Contains(query, "INSERT INTO db_sys_migrations") && len(args) == 4 {
		ns := args[0].Value.(string)
		ver := args[1].Value.(string)
		name := args[2].Value.(string)
		chk := args[3].Value.(string)
		c.st.applied[migrationKey(ns, ver)] = appliedRow{
			Namespace: ns,
			Version:   ver,
			Name:      name,
			Checksum:  chk,
			AppliedAt: time.Now(),
		}
	}
	return driver.RowsAffected(1), nil
}

func (c *mockConn) QueryContext(_ context.Context, query string, _ []driver.NamedValue) (driver.Rows, error) {
	if strings.Contains(query, "FROM db_sys_migrations") {
		data := make([][]driver.Value, 0, len(c.st.applied))
		for _, r := range c.st.applied {
			data = append(data, []driver.Value{r.Namespace, r.Version, r.Name, r.Checksum, r.AppliedAt})
		}
		return &mockRows{
			cols: []string{"namespace", "version", "name", "checksum", "applied_at"},
			data: data,
		}, nil
	}
	return &mockRows{cols: []string{"ok"}}, nil
}

type mockTx struct{}

func (mockTx) Commit() error   { return nil }
func (mockTx) Rollback() error { return nil }

type mockRows struct {
	cols []string
	data [][]driver.Value
	idx  int
}

func (r *mockRows) Columns() []string { return r.cols }
func (r *mockRows) Close() error      { return nil }
func (r *mockRows) Next(dest []driver.Value) error {
	if r.idx >= len(r.data) {
		return io.EOF
	}
	copy(dest, r.data[r.idx])
	r.idx++
	return nil
}

func TestRunnerUpStatusAndChecksumMismatch(t *testing.T) {
	st := &mockState{applied: map[string]appliedRow{}}
	rawDB := sql.OpenDB(&mockConnector{st: st})
	t.Cleanup(func() { _ = rawDB.Close() })
	db := sqlx.NewDb(rawDB, "postgres")

	srcFS := fstest.MapFS{
		"0001_init.sql": {Data: []byte("CREATE TABLE t1 (id int);")},
		"0002_seed.sql": {Data: []byte("INSERT INTO t1 VALUES (1);")},
	}
	runner := NewRunner(db, Source{Namespace: "pnwind", FS: srcFS})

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
	runnerTampered := NewRunner(db, Source{Namespace: "pnwind", FS: tamperedFS})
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
	rawDB := sql.OpenDB(&mockConnector{st: st})
	t.Cleanup(func() { _ = rawDB.Close() })
	db := sqlx.NewDb(rawDB, "postgres")

	srcFS := fstest.MapFS{
		"0001_init.sql": {Data: []byte("CREATE TABLE should_not_exec (id int);")},
	}
	runner := NewRunner(db, Source{Namespace: "pnwind", FS: srcFS})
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
