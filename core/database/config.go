// Package database 提供 PnWind 2.0 原生数据库连接池管理与极简查询原语。
//
// 架构边界：
//   - PostgreSQL：基于 pgx/v5/pgxpool 原生连接池，直出 *pgxpool.Pool 供高并发 API 与业务层零阻力使用；
//   - ClickHouse：基于 clickhouse-go/v2 独立维护标准 *sql.DB，与 PostgreSQL 分池互不耦合；
//   - 所有密码与连接串严禁打印至日志或错误信息中。
package database

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	defaultMaxConns       = 50
	defaultMinConns       = 5
	defaultMaxLifetimeMin = 30
	defaultMaxIdleMin     = 10
	defaultHealthCheckSec = 60
	defaultLifetimeJitter = 5 * time.Minute
)

// Config 描述单个数据库实例的连接与连接池调优配置（对应配置文件 dbs 下的一项）。
// PostgreSQL 与 ClickHouse 共用该结构；各自专属字段仅在对应驱动生效。
type Config struct {
	Tag    string // 库的逻辑标签，如 db1 / db2 / ch1
	Driver string // 驱动类型："postgres" 或 "clickhouse"
	Host   string
	Port   string
	User   string
	Pass   string
	Name   string

	// 连接池调优参数（零值时采用生产安全默认值）
	MaxConns           int // 最大连接数，默认 50（配置文件兼容 maxConnNum）
	MinConns           int // 最小预热连接数，默认 min(5, MaxConns)（兼容 maxIdleNum，支持 minConnNum）
	ConnMaxLifetimeMin int // 连接最大存活时间（分钟），默认 30；PG 自动叠加 Jitter 防同秒过期惊群
	ConnMaxIdleMin     int // 连接最大空闲时间（分钟），默认 10
	HealthCheckSec     int // PG 后台连接健康探活周期（秒），默认 60
	ConnectTimeoutSec  int // 可选建连超时（秒）；<=0 时沿用操作系统 TCP 默认超时

	// PostgreSQL 专属高级选项
	StatementTimeoutMs   int    // 单语句超时（毫秒），<=0 不限制
	SSLMode              string // disable / require / verify-ca / verify-full；为空默认 disable
	SSLRootCert          string // 可选 CA 根证书路径
	QueryExecMode        string // ""(默认 cache_statement) / cache_describe / describe_exec / exec / simple_protocol（适配 PgBouncer 事务池）
	SearchPath           string // 可选默认 schema（写入 runtime search_path，便于多 schema 隔离与临时 schema 测试）
	SlowQueryThresholdMs int    // 可选慢 SQL 告警阈值（毫秒）；<=0 完全关闭（Tracer=nil，零额外开销）

	// ClickHouse 专属选项
	TLS bool // 是否启用 TLS（secure=true）
}

// Validate 校验数据库配置合法性（不触碰网络）。
func (c Config) Validate() error {
	tag := strings.TrimSpace(c.Tag)
	if tag == "" {
		tag = "<unnamed>"
	}
	switch c.Driver {
	case "postgres", "clickhouse":
	default:
		return fmt.Errorf("数据库 [%s] 的 DBDriver 是 %q：只支持 postgres、clickhouse", tag, c.Driver)
	}
	var missing []string
	for _, item := range [][2]string{
		{"DBHost", c.Host},
		{"DBPort", c.Port},
		{"DBUser", c.User},
		{"DBName", c.Name},
	} {
		if strings.TrimSpace(item[1]) == "" {
			missing = append(missing, item[0])
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("数据库 [%s] 的配置缺少 %s", tag, strings.Join(missing, "、"))
	}
	if c.Driver == "postgres" {
		if !ValidPGSSLMode(c.SSLMode) {
			return fmt.Errorf("数据库 [%s] 的 DBSSLMode=%q 不合法：仅支持 disable、require、verify-ca、verify-full", tag, c.SSLMode)
		}
		if !ValidQueryExecMode(c.QueryExecMode) {
			return fmt.Errorf("数据库 [%s] 的 QueryExecMode=%q 不合法：支持 cache_statement、cache_describe、describe_exec、exec、simple_protocol", tag, c.QueryExecMode)
		}
	}
	return nil
}

// ValidPGSSLMode 校验 PostgreSQL sslmode 配置值；空串表示沿用默认 disable。
func ValidPGSSLMode(mode string) bool {
	switch strings.TrimSpace(mode) {
	case "", "disable", "require", "verify-ca", "verify-full":
		return true
	default:
		return false
	}
}

// ValidQueryExecMode 校验 PostgreSQL QueryExecMode 配置值；空串沿用 pgx 默认（cache_statement）。
func ValidQueryExecMode(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "cache_statement", "cache_describe", "describe_exec", "exec", "simple_protocol":
		return true
	default:
		return false
	}
}

func parseQueryExecMode(mode string) (pgx.QueryExecMode, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "cache_statement":
		return pgx.QueryExecModeCacheStatement, true
	case "cache_describe":
		return pgx.QueryExecModeCacheDescribe, true
	case "describe_exec":
		return pgx.QueryExecModeDescribeExec, true
	case "exec":
		return pgx.QueryExecModeExec, true
	case "simple_protocol":
		return pgx.QueryExecModeSimpleProtocol, true
	default:
		return 0, false
	}
}

// IsLoopbackHost 判断数据库主机名是否为本机环回地址（localhost、127.0.0.0/8、::1）。
// 用于对非本机明文数据库连接输出安全提醒，不影响本机开发环境零配置启动。
func IsLoopbackHost(host string) bool {
	h := strings.TrimSpace(host)
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// PostgresDSN 构造 PostgreSQL libpq 键值格式连接串（单引号与反斜杠安全转义；含口令，严禁写入日志）。
func (c Config) PostgresDSN() string {
	sslMode := strings.TrimSpace(c.SSLMode)
	if sslMode == "" {
		sslMode = "disable"
	}
	items := [][2]string{
		{"host", c.Host},
		{"port", c.Port},
		{"user", c.User},
		{"password", c.Pass},
		{"dbname", c.Name},
		{"sslmode", sslMode},
		{"sslrootcert", c.SSLRootCert},
		// 保持 application_name=PnWind，便于数据库侧 pg_stat_activity 识别连接来源
		{"application_name", "PnWind"},
	}
	if c.StatementTimeoutMs > 0 {
		items = append(items, [2]string{"statement_timeout", strconv.Itoa(c.StatementTimeoutMs)})
	}
	if sp := strings.TrimSpace(c.SearchPath); sp != "" {
		items = append(items, [2]string{"search_path", sp})
	}
	quote := strings.NewReplacer(`\`, `\\`, `'`, `\'`)
	var b strings.Builder
	for _, kv := range items {
		if kv[1] == "" {
			continue
		}
		if b.Len() > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(kv[0] + "='" + quote.Replace(kv[1]) + "'")
	}
	return b.String()
}

// BuildPGXPoolConfig 基于 Config 构造生产级调优后的 *pgxpool.Config。
// 自动配置 MaxConns、MinConns 预热、MaxConnLifetimeJitter 防惊群、HealthCheckPeriod 及可选慢 SQL Tracer。
func (c Config) BuildPGXPoolConfig() (*pgxpool.Config, error) {
	if err := c.Validate(); err != nil {
		return nil, err
	}
	if c.Driver != "postgres" {
		return nil, fmt.Errorf("数据库 [%s] 驱动为 %q，无法构造 pgxpool 配置", c.Tag, c.Driver)
	}
	poolCfg, err := pgxpool.ParseConfig(c.PostgresDSN())
	if err != nil {
		return nil, fmt.Errorf("解析数据库 [%s] PostgreSQL 配置失败: %w", c.Tag, err)
	}

	maxConns := c.MaxConns
	if maxConns <= 0 {
		maxConns = defaultMaxConns
	}
	minConns := c.MinConns
	if minConns <= 0 {
		minConns = defaultMinConns
	}
	if minConns > maxConns {
		minConns = maxConns
	}
	lifetimeMin := c.ConnMaxLifetimeMin
	if lifetimeMin <= 0 {
		lifetimeMin = defaultMaxLifetimeMin
	}
	idleMin := c.ConnMaxIdleMin
	if idleMin <= 0 {
		idleMin = defaultMaxIdleMin
	}
	healthSec := c.HealthCheckSec
	if healthSec <= 0 {
		healthSec = defaultHealthCheckSec
	}

	lifetime := time.Duration(lifetimeMin) * time.Minute
	jitter := defaultLifetimeJitter
	if jitter > lifetime/4 {
		jitter = lifetime / 4
	}

	poolCfg.MaxConns = int32(maxConns)
	poolCfg.MinConns = int32(minConns)
	poolCfg.MaxConnLifetime = lifetime
	poolCfg.MaxConnLifetimeJitter = jitter
	poolCfg.MaxConnIdleTime = time.Duration(idleMin) * time.Minute
	poolCfg.HealthCheckPeriod = time.Duration(healthSec) * time.Second

	if c.ConnectTimeoutSec > 0 {
		poolCfg.ConnConfig.ConnectTimeout = time.Duration(c.ConnectTimeoutSec) * time.Second
	}
	if mode, ok := parseQueryExecMode(c.QueryExecMode); ok {
		poolCfg.ConnConfig.DefaultQueryExecMode = mode
	}
	// 仅在显式配置正阈值时挂载慢 SQL Tracer，关闭态保持 nil 做到热路径零开销
	if c.SlowQueryThresholdMs > 0 {
		poolCfg.ConnConfig.Tracer = &slowQueryTracer{
			tag:       c.Tag,
			threshold: time.Duration(c.SlowQueryThresholdMs) * time.Millisecond,
		}
	}
	return poolCfg, nil
}

// ClickHouseDSN 构造 ClickHouse 连接串（clickhouse://user:pass@host:port/dbname，口令自动 URL 转义；严禁写入日志）。
func (c Config) ClickHouseDSN() string {
	u := url.URL{
		Scheme: "clickhouse",
		User:   url.UserPassword(c.User, c.Pass),
		Host:   net.JoinHostPort(c.Host, c.Port),
		Path:   "/" + c.Name,
	}
	if c.TLS {
		u.RawQuery = "secure=true"
	}
	return u.String()
}
