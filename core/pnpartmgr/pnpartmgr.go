// Package pnpartmgr 分区表管理（只适用于 PostgreSQL）：给按月分区的表提前建好后面几个月的分区，
// 自动清理超过保留期的过期按月分区（默认保留 6 个月，支持按管理器或单表配置，设为 0 关闭），
// 并支持查询分区的大小、行数、最近一次清理和分析的时间。
//
// 主表要先建好（PARTITION BY RANGE，分区键是日期列或时间列；演示表 db_demo_partition 是单独一列日期 created_date），
// 分区的名字是 <表名>_<年月>，例如 db_demo_partition_202611。
// 怎么装配见 main.go：启动时 CheckPartitionsAll 检查一次，再往任务管理器登记一个定时任务每天检查。
// 表名是直接拼进 SQL 的，只能传代码里写死的名字，不要把请求里的值当表名传进来。
package pnpartmgr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/jmoiron/sqlx"
)

const (
	// DefaultKeepMonths 默认分区保留月数：保留当月及过去 6 个月的按月分区，更早的自动清理。
	DefaultKeepMonths   = 6
	maxKeepMonths       = 1200 // 保留月数上限（100 年），防止日期计算溢出
	partQueryTimeout    = 30 * time.Second
	partDDLTimeout      = 15 * time.Second
	maxPartIdentLen     = 63 // PostgreSQL 标识符最大字节数，避免截断冲突
	partSuffixLen       = 7  // "_YYYYMM" 后缀长度
	maxPartRecurseLevel = 10 // GetPartitions 递归查询最大深度上限
)

// partIdentPattern 校验分区表名与 schema 名每段均为合法下划线标识符，防止 DDL 注入。
var partIdentPattern = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

// parseTableIdent 校验 "table" 或 "schema.table" 格式的表名，按 PostgreSQL 未加引号规则折叠为小写，
// 并校验追加 "_YYYYMM" 后不超过 63 字节。
func parseTableIdent(tableName string) (schemaLower, tableLower string, err error) {
	parts := strings.Split(tableName, ".")
	if len(parts) < 1 || len(parts) > 2 {
		return "", "", fmt.Errorf("非法的分区表名 %q：仅支持 table 或 schema.table", tableName)
	}
	var schema, table string
	if len(parts) == 2 {
		schema, table = parts[0], parts[1]
		if !partIdentPattern.MatchString(schema) {
			return "", "", fmt.Errorf("非法的 schema 名 %q", schema)
		}
	} else {
		table = parts[0]
	}
	if !partIdentPattern.MatchString(table) {
		return "", "", fmt.Errorf("非法的表名 %q", table)
	}
	if len(table)+partSuffixLen > maxPartIdentLen {
		return "", "", fmt.Errorf("表名 %q 过长（追加月份后缀后超过 PostgreSQL 63 字节限制）", table)
	}
	// PostgreSQL 未加引号表名默认折叠为小写，统一折叠兼顾安全与大小写兼容
	return strings.ToLower(schema), strings.ToLower(table), nil
}

// canonicalTableName 将已校验的小写 schema 和表名拼为规范键（"table" 或 "schema.table"）。
func canonicalTableName(schemaLower, tableLower string) string {
	if schemaLower != "" {
		return schemaLower + "." + tableLower
	}
	return tableLower
}

// parseAndQuoteTable 校验 "table" 或 "schema.table" 格式的表名，按 PostgreSQL 未加引号规则转小写，
// 校验追加 "_YYYYMM" 后不超过 63 字节，并返回安全引用的基础表标识符、分区标识符及原始分区名。
func parseAndQuoteTable(tableName string, monthSuffix string) (quotedBase, quotedPart, rawPart string, err error) {
	schemaLower, tableLower, err := parseTableIdent(tableName)
	if err != nil {
		return "", "", "", err
	}
	partLower := tableLower
	if monthSuffix != "" {
		partLower = tableLower + "_" + monthSuffix
	}
	if schemaLower != "" {
		quotedBase = database.QuoteIdentifier(schemaLower) + "." + database.QuoteIdentifier(tableLower)
		quotedPart = database.QuoteIdentifier(schemaLower) + "." + database.QuoteIdentifier(partLower)
		rawPart = schemaLower + "." + partLower
		return quotedBase, quotedPart, rawPart, nil
	}
	return database.QuoteIdentifier(tableLower), database.QuoteIdentifier(partLower), partLower, nil
}

// clampKeepMonths 规范化保留月数：<= 0 返回 0（不自动清理），超过 maxKeepMonths 时钳制为上限。
func clampKeepMonths(months int) int {
	if months <= 0 {
		return 0
	}
	return min(months, maxKeepMonths)
}

// calcCutoffMonth 计算过期清理的截止月份（UTC 月初 1 日）：当月及之前 keepMonths 个月保留，早于此月的视为过期。
func calcCutoffMonth(now time.Time, keepMonths int) time.Time {
	currentMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return currentMonth.AddDate(0, -keepMonths, 0)
}

// parseMonthlyPartitionMonth 从子分区名中解析标准的 "<baseTableLower>_YYYYMM" 月份。
// 仅匹配严格 6 位合法年月，跳过 DEFAULT、手工命名、备份表或日分区等非本管理器约定的分区名。
func parseMonthlyPartitionMonth(baseTableLower, childName string) (time.Time, bool) {
	prefix := baseTableLower + "_"
	if !strings.HasPrefix(childName, prefix) {
		return time.Time{}, false
	}
	suffix := childName[len(prefix):]
	if len(suffix) != 6 {
		return time.Time{}, false
	}
	for i := 0; i < 6; i++ {
		if suffix[i] < '0' || suffix[i] > '9' {
			return time.Time{}, false
		}
	}
	t, err := time.Parse("200601", suffix)
	if err != nil || t.Format("200601") != suffix {
		return time.Time{}, false
	}
	return time.Date(t.Year(), t.Month(), 1, 0, 0, 0, 0, time.UTC), true
}

// isRangePartitionBound 校验 pg_get_expr(relpartbound, oid) 属于普通 RANGE 分区（显式排除 DEFAULT、LIST、HASH 分区）。
func isRangePartitionBound(bound string) bool {
	trimmed := strings.TrimSpace(bound)
	if trimmed == "" || strings.EqualFold(trimmed, "DEFAULT") {
		return false
	}
	return strings.HasPrefix(strings.ToUpper(trimmed), "FOR VALUES FROM ")
}

// PnPartitionManager 分区管理器（保留期配置并发安全）
type PnPartitionManager struct {
	db              *sqlx.DB
	mu              sync.RWMutex
	keepMonths      int            // 默认保留月数（NewPnPartitionManager 默认 6；0 表示关闭默认自动清理）
	tableKeepMonths map[string]int // 按表覆盖的保留月数（key 为小写 "table" 或 "schema.table"；0 表示该表不清理）
}

// NewPnPartitionManager 创建新的分区管理器，默认自动清理超过 6 个月的过期按月分区。
func NewPnPartitionManager(db *sqlx.DB) *PnPartitionManager {
	pm := &PnPartitionManager{
		db:         db,
		keepMonths: DefaultKeepMonths,
	}
	if db == nil {
		log.Warnf("NewPnPartitionManager: 传入的数据库连接为空，跳过分区日志表初始化")
		return pm
	}
	// 在结构初始化时创建系统分区日志表
	createLogSQL := `
		CREATE TABLE IF NOT EXISTS db_sys_partition_creation_log (
			id BIGSERIAL PRIMARY KEY,
			partition_name VARCHAR(100) NOT NULL,
			table_name VARCHAR(100) NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT CURRENT_TIMESTAMP
		)
	`
	ctx, cancel := context.WithTimeout(context.Background(), partDDLTimeout)
	defer cancel()
	_, err := db.ExecContext(ctx, createLogSQL)
	if err != nil {
		log.Warnf("创建系统分区日志表失败: %v", err)
	} else {
		log.Printf("系统分区日志表初始化完成: db_sys_partition_creation_log")
	}

	return pm
}

// SetKeepMonths 设置管理器默认的分区保留月数：保留当月及过去 months 个月，更早的按月分区在检查时自动清理。
// months <= 0 表示关闭默认自动清理（已通过 SetTableKeepMonths 单独配置的表不受影响）；
// 超过 1200 个月按 1200 个月处理。
func (pm *PnPartitionManager) SetKeepMonths(months int) {
	if pm == nil {
		return
	}
	if months < 0 {
		log.Warnf("SetKeepMonths 收到负数 %d，按 0 处理（关闭默认自动清理）", months)
	}
	keep := clampKeepMonths(months)
	pm.mu.Lock()
	pm.keepMonths = keep
	pm.mu.Unlock()
	if keep == 0 {
		log.Printf("分区管理器默认自动清理已关闭")
	} else {
		log.Printf("分区管理器默认保留月数设为 %d 个月", keep)
	}
}

// SetTableKeepMonths 为指定表单独设置保留月数，优先级高于管理器默认值。
// months <= 0 表示关闭该表的自动清理（永久保留，如订单/财务类分区表）；超过 1200 个月按 1200 个月处理。
// tableName 格式（"table" 或 "schema.table"，不区分大小写）应与后续调用 CheckPartitions 时保持一致。
func (pm *PnPartitionManager) SetTableKeepMonths(tableName string, months int) error {
	if pm == nil {
		return errors.New("分区管理器为空")
	}
	schemaLower, tableLower, err := parseTableIdent(tableName)
	if err != nil {
		log.Errorf("设置表保留月数失败: %v", err)
		return err
	}
	if months < 0 {
		log.Warnf("SetTableKeepMonths(%s) 收到负数 %d，按 0 处理（关闭该表自动清理）", tableName, months)
	}
	key := canonicalTableName(schemaLower, tableLower)
	keep := clampKeepMonths(months)

	pm.mu.Lock()
	if pm.tableKeepMonths == nil {
		pm.tableKeepMonths = make(map[string]int)
	}
	pm.tableKeepMonths[key] = keep
	pm.mu.Unlock()

	if keep == 0 {
		log.Printf("表 %s 已关闭过期分区自动清理", key)
	} else {
		log.Printf("表 %s 分区保留月数设为 %d 个月", key, keep)
	}
	return nil
}

// GetKeepMonths 查询指定表当前生效的保留月数（0 表示关闭自动清理）。
// tableName 为空时返回管理器默认保留月数；非空时优先返回该表的单独配置，未配置则回落为管理器默认值。
func (pm *PnPartitionManager) GetKeepMonths(tableName string) int {
	if pm == nil {
		return 0
	}
	pm.mu.RLock()
	defer pm.mu.RUnlock()

	if tableName != "" {
		if schemaLower, tableLower, err := parseTableIdent(tableName); err == nil {
			key := canonicalTableName(schemaLower, tableLower)
			if v, ok := pm.tableKeepMonths[key]; ok {
				return v
			}
		}
	}
	return pm.keepMonths
}

// PartitionInfo 分区信息结构体（增加统计字段）
type PartitionInfo struct {
	ParentSchema    string     `json:"parent_schema"`
	ParentName      string     `json:"parent_name"`
	ChildSchema     string     `json:"child_schema"`
	ChildName       string     `json:"child_name"`
	PartitionBound  string     `json:"partition_bound"`
	RelationType    string     `json:"relation_type"`
	Level           int        `json:"level"`
	TotalSize       int64      `json:"total_size"`       // 总大小（字节）
	TableSize       int64      `json:"table_size"`       // 表数据大小（字节）
	IndexSize       int64      `json:"index_size"`       // 索引大小（字节）
	LiveTuples      int64      `json:"live_tuples"`      // 活元组数
	DeadTuples      int64      `json:"dead_tuples"`      // 死元组数
	LastAnalyze     *time.Time `json:"last_analyze"`     // 最后分析时间
	LastAutoanalyze *time.Time `json:"last_autoanalyze"` // 最后自动分析时间
	LastVacuum      *time.Time `json:"last_vacuum"`      // 最后清理时间
	LastAutovacuum  *time.Time `json:"last_autovacuum"`  // 最后自动清理时间
}

// PartitionFilter 分区查询过滤器（增加统计过滤条件）
type PartitionFilter struct {
	TableName    string // 表名，支持 "schema.table" 格式
	SchemaName   string // 模式名：只看主表在这个模式里的（指定了 TableName 时不看它）
	ParentOnly   bool   // 只返回第一层的分区（主表的直接下级）
	LeafOnly     bool   // 只返回叶子分区
	MaxLevel     int    // 最大层级限制
	MinSizeBytes int64  // 最小表大小（字节）
	MaxSizeBytes int64  // 最大表大小（字节）
	MinRows      int64  // 最小行数
	MaxRows      int64  // 最大行数
}

// tableExists 表在不在。按连接的 search_path 找，名字也可以写成 "schema.table"
func (pm *PnPartitionManager) tableExists(name string) (bool, error) {
	if pm == nil || pm.db == nil {
		return false, errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	var exists bool
	err := pm.db.GetContext(ctx, &exists, `SELECT EXISTS (SELECT 1 FROM pg_class WHERE oid = to_regclass($1) AND relkind IN ('r', 'p'))`, name)
	return exists, err
}

// relationKind 查询指定对象在 pg_class 中的 relkind（空串表示不存在，'r'/'p' 为表/分区表，'S'/'v'/'i' 等为非表对象）。
func (pm *PnPartitionManager) relationKind(name string) (string, error) {
	if pm == nil || pm.db == nil {
		return "", errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	var kind sql.NullString
	err := pm.db.GetContext(ctx, &kind, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass($1)`, name)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return kind.String, nil
}

// createPartition 创建分区表：已经有了就跳过；建好之后往系统表里记一条分区日志
func (pm *PnPartitionManager) createPartition(tableName string, partitionDate time.Time) error {
	quotedBase, quotedPart, partitionName, err := parseAndQuoteTable(tableName, partitionDate.Format("200601"))
	if err != nil {
		return err
	}
	// 分区的范围写的是不带时区的日期（'2026-11-01' 到 '2026-12-01'）。
	// 分区键是日期列（date，演示表的 created_date 就是）时，范围就是这两个日期本身，和时区没有关系。
	// 分区键是带时区的时间（timestamptz）时，数据库按会话的时区解释它：哪一刻换月跟着数据库的时区走，不跟程序所在机器的时区。
	// 两种情况下，连同一个库的几个实例不管各自在什么系统、什么时区，建出来的分区都一样
	startDate := time.Date(partitionDate.Year(), partitionDate.Month(), 1, 0, 0, 0, 0, time.UTC)
	endDate := startDate.AddDate(0, 1, 0)

	// 检查分区名是否已被占用：已是表/分区表则跳过；若被序列/视图/索引占用则显式报错，防止 IF NOT EXISTS 静默跳过冲突对象
	kind, err := pm.relationKind(partitionName)
	if err != nil {
		return fmt.Errorf("检查分区存在性失败: %w", err)
	}
	if kind == "r" || kind == "p" {
		log.Printf("分区已存在: %s", partitionName)
		return nil
	}
	if kind != "" {
		return fmt.Errorf("创建分区失败: relation %q already exists (relkind=%s)", partitionName, kind)
	}

	// 创建分区SQL：表名与分区名均已过正则白名单校验并双引号转义，IF NOT EXISTS 消除多节点并发 TOCTOU duplicate_table 竞态
	createSQL := fmt.Sprintf(`
		CREATE TABLE IF NOT EXISTS %s PARTITION OF %s
		FOR VALUES FROM ('%s') TO ('%s')
	`, quotedPart, quotedBase, startDate.Format("2006-01-02"), endDate.Format("2006-01-02"))

	if err = pm.execCreate(createSQL); err != nil {
		return fmt.Errorf("创建分区失败: %s - %w", partitionName, err)
	}

	// 记录分区创建日志到系统表。分区这时已经建好了，日志没记上只是少一条记录
	logSQL := `
		INSERT INTO db_sys_partition_creation_log
		(partition_name, table_name, created_at)
		VALUES ($1, $2, $3)
	`
	logCtx, logCancel := context.WithTimeout(context.Background(), partQueryTimeout)
	_, err = pm.db.ExecContext(logCtx, logSQL, partitionName, tableName, time.Now())
	logCancel()
	if err != nil {
		log.Warnf("记录分区日志失败: %v", err)
	}

	log.Printf("分区创建成功: %s", partitionName)
	return nil
}

// execCreate 执行建分区的语句。单独一个事务：这个月份建不出来，不连累别的月份
func (pm *PnPartitionManager) execCreate(createSQL string) error {
	if pm == nil || pm.db == nil {
		return errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partDDLTimeout)
	defer cancel()
	tx, err := pm.db.BeginTxx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback() // 已经提交的话，它什么都不做

	// 建分区要拿主表上最强的锁。主表正被一个没结束的事务占着（例如一个跑了很久的查询）时，这条语句排队等，
	// 它排队期间主表上新来的读写也都排在它后面。所以最多等 5 秒，等不到就放弃这一次：
	// 分区是提前几个月建的，下一轮再建来得及
	if _, err = tx.ExecContext(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, createSQL); err != nil {
		return err
	}
	return tx.Commit()
}

// CheckAndCreatePartitions 检查并创建分区：过去 checkPastMonths 个月到未来 monthsAhead 个月，一个月一个分区。
// 每个月份各自建：有月份建不出来，记下来接着建后面的。这时结果和错误一起返回，错误里是每个失败月份的原因
func (pm *PnPartitionManager) CheckAndCreatePartitions(tableName string, monthsAhead int, checkPastMonths int) (*PartitionOperationResult, error) {
	currentTime := time.Now()
	currentMonth := time.Date(currentTime.Year(), currentTime.Month(), 1, 0, 0, 0, 0, time.UTC)

	// 参数验证：提前校验表名合法性，避免对非法表名逐月重复报错
	if _, _, _, err := parseAndQuoteTable(tableName, "202601"); err != nil {
		return nil, err
	}
	if monthsAhead < 1 || monthsAhead > 12 {
		return nil, fmt.Errorf("monthsAhead 参数必须在 1-12 之间")
	}

	if checkPastMonths < 0 || checkPastMonths > 6 {
		return nil, fmt.Errorf("checkPastMonths 参数必须在 0-6 之间")
	}

	result := &PartitionOperationResult{
		TableName:       tableName,
		MonthsAhead:     monthsAhead,
		CheckPastMonths: checkPastMonths,
		StartTime:       time.Now(),
	}

	log.Printf("开始检查分区，表名: %s, 未来月数: %d, 检查过去月数: %d",
		tableName, monthsAhead, checkPastMonths)

	// 检查过去和未来的月份
	startMonth := -checkPastMonths
	endMonth := monthsAhead

	var errs []error
	for i := startMonth; i <= endMonth; i++ {
		targetMonth := currentMonth.AddDate(0, i, 0)
		result.TotalOperations++

		err := pm.createPartition(tableName, targetMonth)
		if err != nil {
			result.FailedOperations++
			log.Errorf("处理月份 %s 失败: %v", targetMonth.Format("2006-01"), err)
			errs = append(errs, err)
		} else {
			result.SuccessfulOperations++
		}
	}

	result.EndTime = time.Now()
	result.Duration = result.EndTime.Sub(result.StartTime)

	log.Printf("分区检查完成: 成功 %d/%d, 耗时: %v",
		result.SuccessfulOperations, result.TotalOperations, result.Duration)

	return result, errors.Join(errs...)
}

// PartitionOperationResult 分区操作结果
type PartitionOperationResult struct {
	TableName            string
	MonthsAhead          int
	CheckPastMonths      int
	TotalOperations      int
	SuccessfulOperations int
	FailedOperations     int
	StartTime            time.Time
	EndTime              time.Time
	Duration             time.Duration
}

// PartitionCleanupResult 过期分区清理结果
type PartitionCleanupResult struct {
	TableName         string
	KeepMonths        int
	CutoffMonth       string   // 保留的最早月份（YYYY-MM），早于此月的分区会被清理；未执行清理时为空
	DroppedPartitions []string // 本次实际删除的分区名列表（schema.table）
	FailedOperations  int
	StartTime         time.Time
	EndTime           time.Time
	Duration          time.Duration
}

// resolveKeepMonths 解析本次清理应采用的保留月数。
// 未传显式参数时使用该表当前生效配置（单表覆盖优先于管理器默认值）；
// 显式传 0 表示跳过清理；传负数或超过 1 个参数返回错误。
func (pm *PnPartitionManager) resolveKeepMonths(tableName string, explicit []int) (int, error) {
	if len(explicit) > 1 {
		return 0, fmt.Errorf("keepMonths 最多只能传入 1 个参数，实际传入 %d 个", len(explicit))
	}
	if len(explicit) == 1 {
		if explicit[0] < 0 {
			return 0, fmt.Errorf("keepMonths 参数不能为负数（传 0 表示跳过清理）")
		}
		return clampKeepMonths(explicit[0]), nil
	}
	return pm.GetKeepMonths(tableName), nil
}

// childPartitionRow 查询主表直接叶子子分区时使用的行结构。
type childPartitionRow struct {
	ChildSchema    string `db:"child_schema"`
	ChildName      string `db:"child_name"`
	PartitionBound string `db:"partition_bound"`
}

// listDirectLeafPartitions 查询指定声明式分区主表的直接叶子分区列表（不含传统继承表、不含多级分区父表）。
// quotedBase 应为经 parseAndQuoteTable 转义后的表名（如 `"db_demo_partition"` 或 `"public"."db_demo_partition"`），避免保留字表名解析失败。
func (pm *PnPartitionManager) listDirectLeafPartitions(quotedBase string) ([]childPartitionRow, error) {
	if pm == nil || pm.db == nil {
		return nil, errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()

	var rows []childPartitionRow
	err := pm.db.SelectContext(ctx, &rows, `
		SELECT
			c_ns.nspname AS child_schema,
			c.relname    AS child_name,
			COALESCE(pg_get_expr(c.relpartbound, c.oid), '') AS partition_bound
		FROM pg_inherits i
		JOIN pg_class p ON i.inhparent = p.oid
		JOIN pg_class c ON i.inhrelid = c.oid
		JOIN pg_namespace c_ns ON c.relnamespace = c_ns.oid
		WHERE i.inhparent = to_regclass($1)
		  AND p.relkind = 'p'
		  AND c.relispartition = true
		  AND c.relkind = 'r'
		  AND NOT EXISTS (SELECT 1 FROM pg_inherits sub WHERE sub.inhparent = c.oid)
		ORDER BY c.relname ASC
	`, quotedBase)
	if err != nil {
		return nil, err
	}
	return rows, nil
}

// execDropPartition 在独立事务中安全删除单个过期子分区：
// 1. 设置 lock_timeout = '5s'，防止主表存在长事务时长时间阻塞后续业务读写；
// 2. 事务内二次核验该子表仍挂接在目标主表下且为叶子分区，消除列表查询到删除之间被手工 DETACH 归档或被其他实例删除的竞态；
// 3. 执行不带 CASCADE 的 DROP TABLE IF EXISTS，防止意外级联破坏外部依赖对象。
// 返回值 dropped 表示本次是否实际执行了删除。
func (pm *PnPartitionManager) execDropPartition(quotedBase, childSchema, childName string) (bool, error) {
	if pm == nil || pm.db == nil {
		return false, errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partDDLTimeout)
	defer cancel()

	tx, err := pm.db.BeginTxx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()

	if _, err = tx.ExecContext(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		return false, err
	}

	var stillAttached bool
	err = tx.GetContext(ctx, &stillAttached, `
		SELECT EXISTS (
			SELECT 1
			FROM pg_inherits i
			JOIN pg_class p ON i.inhparent = p.oid
			JOIN pg_class c ON i.inhrelid = c.oid
			JOIN pg_namespace ns ON c.relnamespace = ns.oid
			WHERE i.inhparent = to_regclass($1)
			  AND p.relkind = 'p'
			  AND ns.nspname = $2
			  AND c.relname = $3
			  AND c.relispartition = true
			  AND c.relkind = 'r'
			  AND NOT EXISTS (SELECT 1 FROM pg_inherits sub WHERE sub.inhparent = c.oid)
		)
	`, quotedBase, childSchema, childName)
	if err != nil {
		return false, err
	}
	if !stillAttached {
		return false, nil
	}

	quotedChild := database.QuoteIdentifier(childSchema) + "." + database.QuoteIdentifier(childName)
	if _, err = tx.ExecContext(ctx, "DROP TABLE IF EXISTS "+quotedChild); err != nil {
		return false, err
	}
	if err = tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// CleanupExpiredPartitions 清理指定主表的过期按月分区：保留当月及过去 keepMonths 个月，删除更早的标准 "<表名>_YYYYMM" 叶子分区。
// keepMonths 可省略：省略时使用该表当前生效配置（单表覆盖优先于管理器默认 6 个月）；
// 显式传 0 或生效配置为 0 时跳过清理；传负数返回错误。
// 仅删除属于目标主表的直接叶子 RANGE 分区，不触碰 DEFAULT 分区、手工命名分区或多级分区父表；
// 每个过期分区独立事务执行（lock_timeout=5s），某个分区删除失败会记录错误并继续处理后续分区。
func (pm *PnPartitionManager) CleanupExpiredPartitions(tableName string, keepMonths ...int) (*PartitionCleanupResult, error) {
	if pm == nil {
		return nil, errors.New("分区管理器为空")
	}
	schemaLower, tableLower, err := parseTableIdent(tableName)
	if err != nil {
		return nil, err
	}
	keep, err := pm.resolveKeepMonths(tableName, keepMonths)
	if err != nil {
		return nil, err
	}
	if keep == 0 {
		now := time.Now()
		log.Printf("跳过过期分区清理（保留月数为 0）: %s", tableName)
		return &PartitionCleanupResult{
			TableName:  tableName,
			KeepMonths: 0,
			StartTime:  now,
			EndTime:    now,
		}, nil
	}
	if err := pm.EnsureBaseTableExists(tableName); err != nil {
		return nil, err
	}
	return pm.cleanupExpiredPartitions(tableName, schemaLower, tableLower, keep, time.Now())
}

// cleanupExpiredPartitions 执行过期分区清理的核心实现（假定表名已校验且基础表已确认存在）。
func (pm *PnPartitionManager) cleanupExpiredPartitions(tableName, schemaLower, tableLower string, keepMonths int, now time.Time) (*PartitionCleanupResult, error) {
	cutoffMonth := calcCutoffMonth(now, keepMonths)
	result := &PartitionCleanupResult{
		TableName:   tableName,
		KeepMonths:  keepMonths,
		CutoffMonth: cutoffMonth.Format("2006-01"),
		StartTime:   time.Now(),
	}

	quotedBase := database.QuoteIdentifier(tableLower)
	if schemaLower != "" {
		quotedBase = database.QuoteIdentifier(schemaLower) + "." + quotedBase
	}
	children, err := pm.listDirectLeafPartitions(quotedBase)
	if err != nil {
		result.EndTime = time.Now()
		result.Duration = result.EndTime.Sub(result.StartTime)
		return result, fmt.Errorf("查询过期分区列表失败: %w", err)
	}

	var errs []error
	for _, ch := range children {
		if !isRangePartitionBound(ch.PartitionBound) {
			continue
		}
		partMonth, ok := parseMonthlyPartitionMonth(tableLower, ch.ChildName)
		if !ok || !partMonth.Before(cutoffMonth) {
			continue
		}

		dropped, dropErr := pm.execDropPartition(quotedBase, ch.ChildSchema, ch.ChildName)
		if dropErr != nil {
			result.FailedOperations++
			log.Errorf("清理过期分区失败: %s.%s - %v", ch.ChildSchema, ch.ChildName, dropErr)
			errs = append(errs, fmt.Errorf("清理过期分区失败: %s.%s - %w", ch.ChildSchema, ch.ChildName, dropErr))
			continue
		}
		if dropped {
			fullName := ch.ChildSchema + "." + ch.ChildName
			result.DroppedPartitions = append(result.DroppedPartitions, fullName)
			log.Printf("已清理过期分区: %s (保留 %d 个月, 早于 %s)", fullName, keepMonths, result.CutoffMonth)
		}
	}

	result.EndTime = time.Now()
	result.Duration = result.EndTime.Sub(result.StartTime)
	if len(result.DroppedPartitions) > 0 || result.FailedOperations > 0 {
		log.Printf("过期分区清理完成: 表=%s, 保留=%d个月(早于 %s), 已删=%d, 失败=%d, 耗时=%v",
			tableName, keepMonths, result.CutoffMonth, len(result.DroppedPartitions), result.FailedOperations, result.Duration)
	}
	return result, errors.Join(errs...)
}

// CleanupExpiredPartitionsAll 逐张表清理过期按月分区。一张表出错不影响后面的表；
// keepMonths 可省略（按各表各自生效配置清理，默认 6 个月，单表设为 0 的跳过）。
func (pm *PnPartitionManager) CleanupExpiredPartitionsAll(tableNames []string, keepMonths ...int) error {
	if pm == nil {
		return errors.New("分区管理器为空")
	}
	if len(keepMonths) > 1 {
		return fmt.Errorf("keepMonths 最多只能传入 1 个参数，实际传入 %d 个", len(keepMonths))
	}
	if len(keepMonths) == 1 && keepMonths[0] < 0 {
		return fmt.Errorf("keepMonths 参数不能为负数（传 0 表示跳过清理）")
	}
	var errs []error
	for _, tableName := range tableNames {
		if _, err := pm.CleanupExpiredPartitions(tableName, keepMonths...); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", tableName, err))
		}
	}
	return errors.Join(errs...)
}

// EnsureBaseTableExists 确保基础表存在
func (pm *PnPartitionManager) EnsureBaseTableExists(tableName string) error {
	// 检查基础表是否存在
	exists, err := pm.tableExists(tableName)
	if err != nil {
		return fmt.Errorf("检查基础表存在性失败: %w", err)
	}

	if !exists {
		return fmt.Errorf("基础表不存在: %s，请先创建基础表", tableName)
	}

	return nil
}

// parseTableName 解析表名字符串，支持 "schema.table" 格式
func (pm *PnPartitionManager) parseTableName(tableName string) (schema, table string) {
	parts := strings.Split(tableName, ".")
	if len(parts) == 2 {
		return parts[0], parts[1]
	}
	return "", tableName // 如果没有点，认为只有表名
}

// GetPartitions 使用过滤器查询分区信息，包含表数据统计（兼容版本）
func (pm *PnPartitionManager) GetPartitions(filter *PartitionFilter) ([]PartitionInfo, error) {
	log.Printf("开始查询分区信息，filter: %+v", filter)

	var whereConditions []string
	var args []any
	var argIndex = 1

	baseQuery := `
    WITH RECURSIVE partition_info AS (
        SELECT
            p.oid AS parent_oid,
            c.oid AS child_oid,
            p.relname AS parent_name,
            c.relname AS child_name,
            p_ns.nspname AS parent_schema,
            c_ns.nspname AS child_schema,
            COALESCE(pg_get_expr(c.relpartbound, c.oid), '') AS partition_bound,
            CASE
                WHEN c.relkind = 'p' THEN '分区表'
                ELSE '子分区'
            END AS relation_type,
            0 AS level,
            -- 表统计信息（使用兼容的函数）
            pg_total_relation_size(c.oid) AS total_size,
            pg_relation_size(c.oid) AS table_size,
            pg_indexes_size(c.oid) AS index_size,
            -- 行数统计：直接调统计函数（pg_stat_all_tables 这个视图就是用它们定义的，逐行去查视图要慢几倍）
            pg_stat_get_live_tuples(c.oid) AS live_tuples,
            pg_stat_get_dead_tuples(c.oid) AS dead_tuples,
            -- 维护时间：同上
            pg_stat_get_last_analyze_time(c.oid) AS last_analyze,
            pg_stat_get_last_autoanalyze_time(c.oid) AS last_autoanalyze,
            pg_stat_get_last_vacuum_time(c.oid) AS last_vacuum,
            pg_stat_get_last_autovacuum_time(c.oid) AS last_autovacuum
        FROM pg_inherits i
        JOIN pg_class p ON i.inhparent = p.oid
        JOIN pg_class c ON i.inhrelid = c.oid
        JOIN pg_namespace p_ns ON p.relnamespace = p_ns.oid
        JOIN pg_namespace c_ns ON c.relnamespace = c_ns.oid
        WHERE p.relkind IN ('p', 'r')
    `

	// 构建过滤条件
	if filter != nil {
		if filter.TableName != "" {
			schema, table := pm.parseTableName(filter.TableName)
			if schema != "" {
				whereConditions = append(whereConditions, fmt.Sprintf("p_ns.nspname = $%d", argIndex))
				args = append(args, schema)
				argIndex++
			}
			if table != "" {
				whereConditions = append(whereConditions, fmt.Sprintf("p.relname = $%d", argIndex))
				args = append(args, table)
				argIndex++
			}
		} else if filter.SchemaName != "" {
			whereConditions = append(whereConditions, fmt.Sprintf("p_ns.nspname = $%d", argIndex))
			args = append(args, filter.SchemaName)
			argIndex++
		}
	}

	// 没有指定表名时，只从最顶层的表开始往下找。
	// 多级分区里的子分区表既是别人的下级、又有自己的下级，把它也当起点的话，它的下级会出现两次
	if filter == nil || filter.TableName == "" {
		whereConditions = append(whereConditions, "NOT EXISTS (SELECT 1 FROM pg_inherits up WHERE up.inhrelid = p.oid)")
	}

	// 添加WHERE条件
	if len(whereConditions) > 0 {
		baseQuery += " AND " + strings.Join(whereConditions, " AND ")
	}

	// 递归部分：MaxLevel 钳制在 [1, maxPartRecurseLevel] 防止畸形递归深度消耗 DB 资源
	maxLevel := maxPartRecurseLevel
	if filter != nil && filter.MaxLevel > 0 {
		maxLevel = min(filter.MaxLevel, maxPartRecurseLevel)
	}
	recursiveWhere := fmt.Sprintf("pi.level < $%d", argIndex)
	args = append(args, maxLevel)
	argIndex++

	recursivePart := fmt.Sprintf(`
        UNION ALL

        SELECT
            pi.child_oid AS parent_oid,
            c.oid AS child_oid,
            pi.child_name AS parent_name,
            c.relname AS child_name,
            pi.child_schema AS parent_schema,
            c_ns.nspname AS child_schema,
            COALESCE(pg_get_expr(c.relpartbound, c.oid), '') AS partition_bound,
            CASE
                WHEN c.relkind = 'p' THEN '子分区表'
                ELSE '叶子分区'
            END AS relation_type,
            pi.level + 1 AS level,
            -- 表统计信息（递归部分使用相同方法）
            pg_total_relation_size(c.oid) AS total_size,
            pg_relation_size(c.oid) AS table_size,
            pg_indexes_size(c.oid) AS index_size,
            pg_stat_get_live_tuples(c.oid) AS live_tuples,
            pg_stat_get_dead_tuples(c.oid) AS dead_tuples,
            pg_stat_get_last_analyze_time(c.oid) AS last_analyze,
            pg_stat_get_last_autoanalyze_time(c.oid) AS last_autoanalyze,
            pg_stat_get_last_vacuum_time(c.oid) AS last_vacuum,
            pg_stat_get_last_autovacuum_time(c.oid) AS last_autovacuum
        FROM partition_info pi
        JOIN pg_inherits i ON i.inhparent = pi.child_oid
        JOIN pg_class c ON i.inhrelid = c.oid
        JOIN pg_namespace c_ns ON c.relnamespace = c_ns.oid
        WHERE %s
    )`, recursiveWhere)

	// 最终SELECT部分
	selectPart := `
    SELECT
        parent_schema,
        parent_name,
        child_schema,
        child_name,
        partition_bound,
        relation_type,
        level,
        total_size,
        table_size,
        index_size,
        COALESCE(live_tuples, 0) as live_tuples,
        COALESCE(dead_tuples, 0) as dead_tuples,
        last_analyze,
        last_autoanalyze,
        last_vacuum,
        last_autovacuum
    FROM partition_info
    `

	// 最终过滤条件
	var finalConditions []string
	if filter != nil {
		if filter.ParentOnly {
			finalConditions = append(finalConditions, "level = 0")
		}
		if filter.LeafOnly {
			finalConditions = append(finalConditions, `
                relation_type != '分区表' AND relation_type != '子分区表'
            `)
		}
		if filter.MinSizeBytes > 0 {
			finalConditions = append(finalConditions, fmt.Sprintf("total_size >= $%d", argIndex))
			args = append(args, filter.MinSizeBytes)
			argIndex++
		}
		if filter.MaxSizeBytes > 0 {
			finalConditions = append(finalConditions, fmt.Sprintf("total_size <= $%d", argIndex))
			args = append(args, filter.MaxSizeBytes)
			argIndex++
		}
		if filter.MinRows > 0 {
			finalConditions = append(finalConditions, fmt.Sprintf("COALESCE(live_tuples, 0) >= $%d", argIndex))
			args = append(args, filter.MinRows)
			argIndex++
		}
		if filter.MaxRows > 0 {
			finalConditions = append(finalConditions, fmt.Sprintf("COALESCE(live_tuples, 0) <= $%d", argIndex))
			args = append(args, filter.MaxRows)
		}
	}

	if len(finalConditions) > 0 {
		selectPart += " WHERE " + strings.Join(finalConditions, " AND ")
	}

	selectPart += " ORDER BY parent_schema, parent_name, level, child_name;"

	query := baseQuery + recursivePart + selectPart

	//log.Printf("执行的SQL查询:\n%s", query)
	//log.Printf("查询参数: %v", args)

	// 检查数据库连接
	if pm == nil || pm.db == nil {
		return nil, fmt.Errorf("数据库连接为空")
	}

	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	rows, err := pm.db.QueryContext(ctx, query, args...)
	if err != nil {
		log.Errorf("SQL查询失败: %v", err)
		return nil, fmt.Errorf("查询分区信息失败: %w", err)
	}
	defer rows.Close()

	var partitions []PartitionInfo
	rowCount := 0

	for rows.Next() {
		rowCount++
		var pi PartitionInfo
		var (
			lastAnalyze, lastAutoanalyze sql.NullTime
			lastVacuum, lastAutovacuum   sql.NullTime
			liveTuples, deadTuples       sql.NullInt64
		)

		err := rows.Scan(
			&pi.ParentSchema,
			&pi.ParentName,
			&pi.ChildSchema,
			&pi.ChildName,
			&pi.PartitionBound,
			&pi.RelationType,
			&pi.Level,
			&pi.TotalSize,
			&pi.TableSize,
			&pi.IndexSize,
			&liveTuples,
			&deadTuples,
			&lastAnalyze,
			&lastAutoanalyze,
			&lastVacuum,
			&lastAutovacuum,
		)
		if err != nil {
			log.Errorf("扫描行数据失败: %v", err)
			return nil, fmt.Errorf("扫描分区信息失败: %w", err)
		}

		// 处理可能为NULL的字段
		if liveTuples.Valid {
			pi.LiveTuples = liveTuples.Int64
		}
		if deadTuples.Valid {
			pi.DeadTuples = deadTuples.Int64
		}
		if lastAnalyze.Valid {
			pi.LastAnalyze = &lastAnalyze.Time
		}
		if lastAutoanalyze.Valid {
			pi.LastAutoanalyze = &lastAutoanalyze.Time
		}
		if lastVacuum.Valid {
			pi.LastVacuum = &lastVacuum.Time
		}
		if lastAutovacuum.Valid {
			pi.LastAutovacuum = &lastAutovacuum.Time
		}

		partitions = append(partitions, pi)
	}

	if err := rows.Err(); err != nil {
		log.Errorf("遍历行时出错: %v", err)
		return nil, fmt.Errorf("遍历分区信息失败: %w", err)
	}

	log.Printf("成功查询到 %d 个分区", len(partitions))
	return partitions, nil
}

// FormatSize 格式化字节大小为可读格式
func (pm *PnPartitionManager) FormatSize(bytes int64) string {
	units := []string{"B", "KB", "MB", "GB", "TB"}
	size := float64(bytes)
	unitIndex := 0

	for size >= 1024 && unitIndex < len(units)-1 {
		size /= 1024
		unitIndex++
	}

	return fmt.Sprintf("%.2f %s", size, units[unitIndex])
}

// FormatTime 格式化时间显示
func (pm *PnPartitionManager) FormatTime(t *time.Time) string {
	if t == nil {
		return "从未"
	}
	return t.Format("2006-01-02 15:04:05")
}

// PrintPartitionTreeWithStats 带统计信息的分区树打印
func (pm *PnPartitionManager) PrintPartitionTreeWithStats(partitions []PartitionInfo) {
	currentParent := ""

	for _, part := range partitions {
		parentKey := part.ParentSchema + "." + part.ParentName
		if parentKey != currentParent {
			fmt.Printf("\n📁 主表: %s.%s\n", part.ParentSchema, part.ParentName)
			currentParent = parentKey
		}

		indent := ""
		for i := 0; i < part.Level; i++ {
			indent += "  "
		}

		icon := "📄"
		if part.RelationType == "分区表" || part.RelationType == "子分区表" {
			icon = "📂"
		}

		fmt.Printf("%s%s %s.%s (%s, 层级: %d)\n",
			indent, icon, part.ChildSchema, part.ChildName,
			part.RelationType, part.Level)

		// 显示统计信息
		if part.LiveTuples > 0 || part.TotalSize > 0 {
			fmt.Printf("%s  数据: %s 行, 总大小: %s (表: %s, 索引: %s)\n",
				indent,
				pm.formatNumber(part.LiveTuples),
				pm.FormatSize(part.TotalSize),
				pm.FormatSize(part.TableSize),
				pm.FormatSize(part.IndexSize))
		}

		if part.DeadTuples > 0 {
			fmt.Printf("%s  死元组: %s, 需要清理\n",
				indent, pm.formatNumber(part.DeadTuples))
		}

		if part.PartitionBound != "" {
			fmt.Printf("%s  约束: %s\n", indent, part.PartitionBound)
		}

		// 显示维护信息
		if part.LastAnalyze != nil || part.LastVacuum != nil {
			fmt.Printf("%s  维护: 分析(%s) 清理(%s)\n",
				indent,
				pm.FormatTime(part.LastAnalyze),
				pm.FormatTime(part.LastVacuum))
		}
	}
}

// formatNumber 格式化数字显示
func (pm *PnPartitionManager) formatNumber(n int64) string {
	if n < 1000 {
		return fmt.Sprintf("%d", n)
	} else if n < 1000000 {
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	} else if n < 1000000000 {
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	} else {
		return fmt.Sprintf("%.1fB", float64(n)/1000000000)
	}
}

// GetPartitionStats 获取分区统计信息。表名按连接的 search_path 找，也可以写成 "schema.table"
func (pm *PnPartitionManager) GetPartitionStats(tableName string) (map[string]any, error) {
	if pm == nil || pm.db == nil {
		return nil, errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	stats := make(map[string]any)

	// 获取分区数量
	var partitionCount int
	err := pm.db.GetContext(ctx, &partitionCount, `
		SELECT COUNT(*) FROM pg_inherits i
		WHERE i.inhparent = to_regclass($1)
	`, tableName)
	if err != nil {
		return nil, err
	}
	stats["partition_count"] = partitionCount

	// 获取最近创建的分区
	var latestPartition string
	err = pm.db.GetContext(ctx, &latestPartition, `
		SELECT c.relname
		FROM pg_inherits i
		JOIN pg_class c ON i.inhrelid = c.oid
		WHERE i.inhparent = to_regclass($1)
		ORDER BY c.relname DESC
		LIMIT 1
	`, tableName)
	if err == nil {
		stats["latest_partition"] = latestPartition
	}

	// 获取总数据量估算
	var totalSize string
	err = pm.db.GetContext(ctx, &totalSize, `
		SELECT pg_size_pretty(SUM(pg_total_relation_size(c.oid)))
		FROM pg_inherits i
		JOIN pg_class c ON i.inhrelid = c.oid
		WHERE i.inhparent = to_regclass($1)
	`, tableName)
	if err == nil {
		stats["total_size"] = totalSize
	}

	return stats, nil
}

// CheckPartitions 检查一张表：基础表在不在，补建分区，按保留期自动清理过期分区（默认 6 个月，设为 0 关闭），
// 再把分区的统计信息记进日志。
func (pm *PnPartitionManager) CheckPartitions(tableName string, monthsAhead int, checkPastMonths int) error {
	log.Printf("执行分区检查: %s, %s", tableName, time.Now().Format("2006-01-02 15:04:05"))

	// 确保基础表存在
	err := pm.EnsureBaseTableExists(tableName)
	if err != nil {
		log.Errorf("确保基础表存在失败: %v", err)
		return err
	}

	// 执行分区检查与补建
	result, err := pm.CheckAndCreatePartitions(tableName, monthsAhead, checkPastMonths)
	if err != nil {
		log.Errorf("分区检查失败: %v", err)
		return err
	}
	log.Printf("分区检查完成: %+v", result)

	// 按该表生效的保留月数自动清理过期分区；若保留月数小于 checkPastMonths 则按 checkPastMonths 保护，避免刚补建又立即删除
	var cleanErr error
	if keepMonths := pm.GetKeepMonths(tableName); keepMonths > 0 {
		if keepMonths < checkPastMonths {
			log.Warnf("表 %s 的保留月数(%d)小于检查过去月数(%d)，本次自动清理按 %d 个月保护，避免刚补建的分区被立即删除",
				tableName, keepMonths, checkPastMonths, checkPastMonths)
			keepMonths = checkPastMonths
		}
		schemaLower, tableLower, parseErr := parseTableIdent(tableName)
		if parseErr != nil {
			cleanErr = parseErr
		} else if _, err := pm.cleanupExpiredPartitions(tableName, schemaLower, tableLower, keepMonths, time.Now()); err != nil {
			log.Errorf("清理过期分区失败: %v", err)
			cleanErr = err
		}
	}

	// 获取并记录统计信息（放在清理之后以反映最新分区数量和体积）
	stats, statsErr := pm.GetPartitionStats(tableName)
	if statsErr != nil {
		log.Errorf("分区统计失败: %v", statsErr)
		return errors.Join(cleanErr, statsErr)
	}

	log.Printf("分区统计: %+v", stats)
	return cleanErr
}

// CheckPartitionsAll 逐张表检查分区。一张表出错不影响后面的表（原因 CheckPartitions 已经记进日志）；
// 有表出错时返回错误，里面是每张出错的表和原因
func (pm *PnPartitionManager) CheckPartitionsAll(tableNames []string, monthsAhead int, checkPastMonths int) error {
	var errs []error
	for _, tableName := range tableNames {
		err := pm.CheckPartitions(tableName, monthsAhead, checkPastMonths)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", tableName, err))
		}
	}
	return errors.Join(errs...)
}

// RunScheduledTask 运行定时任务：每隔 interval 检查一次，quit 关闭时返回。
// 它是一个循环，要交给任务管理器当常驻协程运行，进程退出时才会等它做完手上这一次：
//
//	tasks := core.GConfig.Tasks
//	tasks.Go("分区检查", func(ctx context.Context) error {
//		pm.RunScheduledTask(tasks.Quit(), 24*time.Hour, tableNames, 3, 1)
//		return nil
//	})
//
// 想按钟点跑（例如每天 3 点），用任务管理器的定时任务，写法见 main.go
func (pm *PnPartitionManager) RunScheduledTask(quit <-chan struct{}, interval time.Duration, tableNames []string, monthsAhead int, checkPastMonths int) {
	if interval <= 0 {
		log.Errorf("启动定时分区检查任务失败: interval 必须大于 0，实际为 %v", interval)
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	log.Printf("启动定时分区检查任务，间隔: %v, 监控的表: %s", interval, strings.Join(tableNames, ","))

	for {
		select {
		case <-quit:
			return
		case <-ticker.C:
			// 出错的原因 CheckPartitions 已经记进日志，这里不用再记
			_ = pm.CheckPartitionsAll(tableNames, monthsAhead, checkPastMonths)
		}
	}
}
