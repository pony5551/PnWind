package database

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ClickHouse/clickhouse-go/v2"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// clearPGEnv 测试期间把进程里以 PG 开头的环境变量去掉，结束时恢复。
// pgx 解析连接串时会读它们（PGSERVICE、PGCLIENTENCODING 之类）：机器上碰巧设了的话，解析结果就不只取决于连接串了。
func clearPGEnv(t *testing.T) {
	t.Helper()
	for _, kv := range os.Environ() {
		name, value, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(strings.ToUpper(name), "PG") {
			os.Unsetenv(name)
			t.Cleanup(func() { os.Setenv(name, value) })
		}
	}
}

// 口令的各种写法：空格、引号、反斜杠、URL 里有特殊含义的字符、空串。
var passwords = []string{"abc123", "pa ss", `pa\ss`, "'abc", "abc'def", `p' w\d`, "p@ss:w/rd#1?x=%41", "a=b", ""}

// PostgreSQL 的连接串交给 pgx 解析，每一项都要原样读得回来。
func TestPostgresDSNRoundTrip(t *testing.T) {
	clearPGEnv(t)
	for _, pass := range passwords {
		c := Config{Host: "10.0.0.8", Port: "5432", User: "u ser", Pass: pass, Name: "my db"}
		cfg, err := pgx.ParseConfig(c.PostgresDSN())
		if err != nil {
			t.Errorf("口令 %q：连接串解析出错: %v", pass, err)
			continue
		}
		if cfg.Host != c.Host || cfg.Port != 5432 || cfg.User != c.User || cfg.Database != c.Name {
			t.Errorf("口令 %q：解析出来 host=%q port=%d user=%q dbname=%q", pass, cfg.Host, cfg.Port, cfg.User, cfg.Database)
		}
		if pass != "" && cfg.Password != pass { // 空口令不写进连接串，pgx 会另外去找（口令文件），这里不比
			t.Errorf("口令 %q 被解析成了 %q", pass, cfg.Password)
		}
		if cfg.TLSConfig != nil || cfg.RuntimeParams["application_name"] != "PnWind" {
			t.Errorf("固定的项不对：tls=%v application_name=%q", cfg.TLSConfig != nil, cfg.RuntimeParams["application_name"])
		}
		if len(cfg.RuntimeParams) != 1 {
			t.Errorf("口令 %q：多出了连接参数 %v", pass, cfg.RuntimeParams)
		}
	}
}

// 空值不写进连接串：口令是空的时候，尤其不能把后面的项吃掉。
func TestPostgresDSNSkipsEmpty(t *testing.T) {
	got := Config{Host: "h", Name: "db"}.PostgresDSN()
	want := `host='h' dbname='db' sslmode='disable' application_name='PnWind'`
	if got != want {
		t.Errorf("连接串是 %s\n期望 %s", got, want)
	}
}

// 验证 StatementTimeoutMs、SearchPath、QueryExecMode、SlowQueryThresholdMs 与连接池调优参数解析。
func TestPostgresPoolConfigOptions(t *testing.T) {
	clearPGEnv(t)
	c := Config{
		Tag:                  "db1",
		Driver:               "postgres",
		Host:                 "127.0.0.1",
		Port:                 "5432",
		User:                 "u",
		Name:                 "db",
		MaxConns:             40,
		MinConns:             4,
		StatementTimeoutMs:   30000,
		SearchPath:           "tenant_a,public",
		QueryExecMode:        "exec",
		SlowQueryThresholdMs: 250,
	}
	poolCfg, err := c.BuildPGXPoolConfig()
	if err != nil {
		t.Fatalf("BuildPGXPoolConfig 失败: %v", err)
	}
	if got := poolCfg.ConnConfig.RuntimeParams["statement_timeout"]; got != "30000" {
		t.Errorf("statement_timeout = %q，期望 30000", got)
	}
	if got := poolCfg.ConnConfig.RuntimeParams["search_path"]; got != "tenant_a,public" {
		t.Errorf("search_path = %q，期望 tenant_a,public", got)
	}
	if poolCfg.ConnConfig.DefaultQueryExecMode != pgx.QueryExecModeExec {
		t.Errorf("DefaultQueryExecMode = %v，期望 QueryExecModeExec", poolCfg.ConnConfig.DefaultQueryExecMode)
	}
	if poolCfg.MaxConns != 40 || poolCfg.MinConns != 4 {
		t.Errorf("连接数配置不符: max=%d min=%d", poolCfg.MaxConns, poolCfg.MinConns)
	}
	if poolCfg.ConnConfig.Tracer == nil {
		t.Error("配置 SlowQueryThresholdMs > 0 时应挂载慢查询 Tracer")
	}

	// 非法 QueryExecMode 必须被拒绝
	badMode := c
	badMode.QueryExecMode = "invalid_mode"
	if _, err := badMode.BuildPGXPoolConfig(); err == nil || !strings.Contains(err.Error(), "QueryExecMode") {
		t.Fatalf("非法 QueryExecMode 应当报错，实际: %v", err)
	}
}

// 验证 PostgreSQL SSLMode/SSLRootCert、ClickHouse TLS 以及环回主机判定逻辑。
func TestDatabaseTLSAndLoopback(t *testing.T) {
	clearPGEnv(t)
	pgTLS := Config{
		Host:        "10.0.0.8",
		Port:        "5432",
		User:        "u",
		Name:        "db",
		SSLMode:     "verify-full",
		SSLRootCert: "/etc/ssl/certs/pg-ca.crt",
	}
	dsn := pgTLS.PostgresDSN()
	if !strings.Contains(dsn, "sslmode='verify-full'") || !strings.Contains(dsn, "sslrootcert='/etc/ssl/certs/pg-ca.crt'") {
		t.Fatalf("PostgreSQL TLS 连接串缺少 sslmode 或 sslrootcert: %s", dsn)
	}
	// 非法 DBSSLMode 必须在连接前被拒绝
	bad := Config{Tag: "db1", Driver: "postgres", Host: "127.0.0.1", Port: "5432", User: "u", Name: "db", SSLMode: "allow-anything"}
	if _, err := OpenPG(context.Background(), bad); err == nil || !strings.Contains(err.Error(), "DBSSLMode") {
		t.Fatalf("非法 DBSSLMode 应当报错，实际: %v", err)
	}

	// ClickHouse 开启 TLS 附带 secure=true
	chTLS := Config{Host: "10.0.0.9", Port: "9440", User: "default", Name: "analytics", TLS: true}
	if got := chTLS.ClickHouseDSN(); !strings.Contains(got, "secure=true") {
		t.Fatalf("ClickHouse 开启 TLS 后应包含 secure=true，实际: %s", got)
	}

	// 环回主机识别
	for _, h := range []string{"localhost", "LOCALHOST", "127.0.0.1", "::1"} {
		if !IsLoopbackHost(h) {
			t.Errorf("IsLoopbackHost(%q) 应为 true", h)
		}
	}
	for _, h := range []string{"10.0.0.8", "192.168.1.10", "db.prod.internal", ""} {
		if IsLoopbackHost(h) {
			t.Errorf("IsLoopbackHost(%q) 应为 false", h)
		}
	}
}

// ClickHouse 的连接串交给它的驱动解析，每一项都要原样读得回来。
func TestClickhouseDSNRoundTrip(t *testing.T) {
	for _, pass := range passwords {
		c := Config{Host: "10.0.0.8", Port: "9000", User: "us@er", Pass: pass, Name: "my_db"}
		opt, err := clickhouse.ParseDSN(c.ClickHouseDSN())
		if err != nil {
			t.Errorf("口令 %q：连接串解析出错", pass) // 错误里可能带着连接串，不打印
			continue
		}
		if len(opt.Addr) != 1 || opt.Addr[0] != "10.0.0.8:9000" || opt.Auth.Username != c.User || opt.Auth.Password != pass || opt.Auth.Database != c.Name {
			t.Errorf("口令 %q：解析出来 addr=%v user=%q password=%q database=%q", pass, opt.Addr, opt.Auth.Username, opt.Auth.Password, opt.Auth.Database)
		}
	}
	// 主机是 IPv6 地址时要带方括号
	if got := (Config{Host: "::1", Port: "9000", User: "default", Name: "default"}).ClickHouseDSN(); got != "clickhouse://default:@[::1]:9000/default" {
		t.Errorf("IPv6 的连接串是 %s", got)
	}
}

// 验证 ClickHouse 驱动已编入且不支持的驱动在 Manager.Open 阶段被立即拒绝。
func TestDriversAndManagerBasics(t *testing.T) {
	if !slices.Contains(sql.Drivers(), "clickhouse") {
		t.Errorf("驱动 clickhouse 没有注册")
	}
	m := NewManager()
	err := m.Open(context.Background(), Config{Tag: "db9", Driver: "sqlserver"})
	if err == nil || !strings.Contains(err.Error(), "db9") || !strings.Contains(err.Error(), "postgres、clickhouse") {
		t.Errorf("应当拒绝不支持的驱动并指出库标签，得到 %v", err)
	}

	// 测试桩注入与注销（同时校验无锁原子快照 MainPool / LookupPG）
	stub := &pgxpool.Pool{}
	m.RegisterPG("db1", stub)
	got, err := m.Main()
	if err != nil || got != stub {
		t.Fatalf("RegisterPG 后 Main 应返回已注入池: got=%v err=%v", got, err)
	}
	if m.MainPool() != stub {
		t.Fatal("MainPool 应无锁返回已注入的主连接池")
	}
	if p, ok := m.LookupPG("db1"); !ok || p != stub {
		t.Fatalf("LookupPG(db1) 期望命中注入池，实际 ok=%v p=%v", ok, p)
	}
	if p, ok := m.LookupPG("db2"); ok || p != nil {
		t.Fatalf("未注册的 db2 不应命中，实际 ok=%v p=%v", ok, p)
	}
	m.UnregisterPG("db1")
	if _, err := m.Main(); err == nil {
		t.Fatal("UnregisterPG 后 Main 应返回未连接错误")
	}
	if m.MainPool() != nil {
		t.Fatal("UnregisterPG 后 MainPool 应返回 nil")
	}
	// 空 Manager 关闭安全无错误
	if err := m.Close(); err != nil {
		t.Errorf("空 Manager 关闭不应报错: %v", err)
	}
}

// 连真实的 PostgreSQL，只做只读查询、只读事务与批量查询验证，另外用错的口令连一次。
// 连接串取自环境变量 PNWIND_TEST_DSN（URL 形式），没有设置就跳过。
func TestDBOpenReal(t *testing.T) {
	conf, ok := testConfig(t)
	if !ok {
		t.Skip("没有设置 PNWIND_TEST_DSN，跳过连库测试")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := OpenPG(ctx, conf)
	if err != nil {
		t.Fatal("连不上数据库（错误内容不输出）")
	}
	n, err := GetScalar[int](ctx, pool, "select $1::int", 1)
	if err != nil || n != 1 {
		t.Errorf("GetScalar 得到 %d，%v", n, err)
	}
	app, err := GetScalar[string](ctx, pool, "select application_name from pg_stat_activity where pid = pg_backend_pid()")
	if err != nil || app != "PnWind" {
		t.Errorf("连接在数据库那边的名字是 %q，%v", app, err)
	}
	if got := pool.Config().MaxConns; got != defaultMaxConns {
		t.Errorf("没有配置时最大连接数是 %d，期望 %d", got, defaultMaxConns)
	}

	// 验证 ReadTx 与 ExecBatch
	if err := ReadTx(ctx, pool, func(tx pgx.Tx) error {
		v, err := GetScalar[int](ctx, tx, "select 42")
		if err != nil || v != 42 {
			t.Errorf("ReadTx 查询得到 %d, %v", v, err)
		}
		return nil
	}); err != nil {
		t.Errorf("ReadTx 失败: %v", err)
	}
	var batch pgx.Batch
	batch.Queue("SELECT 1")
	batch.Queue("SELECT 2")
	if err := ExecBatch(ctx, pool, &batch); err != nil {
		t.Errorf("ExecBatch 失败: %v", err)
	}
	pool.Close()

	conf.MaxConns = 7
	pool2, err := OpenPG(ctx, conf)
	if err != nil {
		t.Fatal("带 MaxConns=7 连不上数据库（错误内容不输出）")
	}
	if got := pool2.Config().MaxConns; got != 7 {
		t.Errorf("MaxConns 没有生效：%d", got)
	}
	pool2.Close()

	// 口令不对：返回错误，错误里要有库的标签，不能带口令。
	bad := conf
	bad.Pass = "wrong password'for\\test"
	badPool, err := OpenPG(ctx, bad)
	switch {
	case err == nil: // 这个库对本机不验口令（trust 认证），这一项测不了
		badPool.Close()
		t.Log("用错的口令也连上了：这个库不验口令，跳过口令不对的检查")
	case !strings.Contains(err.Error(), "[db1]") || strings.Contains(err.Error(), "wrong") || strings.Contains(err.Error(), `\test`):
		t.Error("口令不对时的错误应当带库的标签，而且不能带出口令（错误内容不输出）")
	}
}

// testConfig 把 PNWIND_TEST_DSN 拆成 Config。
func testConfig(t *testing.T) (Config, bool) {
	t.Helper()
	raw := os.Getenv("PNWIND_TEST_DSN")
	if raw == "" {
		return Config{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.User == nil {
		t.Fatal("PNWIND_TEST_DSN 不是合法的连接串，应当形如 postgres://用户:口令@主机:端口/库名")
	}
	pass, _ := u.User.Password()
	return Config{
		Tag:    "db1",
		Driver: "postgres",
		Host:   u.Hostname(),
		Port:   u.Port(),
		User:   u.User.Username(),
		Pass:   pass,
		Name:   strings.TrimPrefix(u.Path, "/"),
	}, true
}
