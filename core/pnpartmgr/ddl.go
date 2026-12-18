// 文件职责（ddl.go）：基础表存在性检查与按月 RANGE 分区建表 DDL 执行（含 5s lock_timeout 事务隔离与分区日志落库）。
package pnpartmgr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/jackc/pgx/v5"
)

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

// tableExists 表在不在。按连接的 search_path 找，名字也可以写成 "schema.table"
func (pm *PnPartitionManager) tableExists(name string) (bool, error) {
	if pm == nil || pm.db == nil {
		return false, errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	exists, err := database.GetScalar[bool](ctx, pm.db, `SELECT EXISTS (SELECT 1 FROM pg_class WHERE oid = to_regclass($1) AND relkind IN ('r', 'p'))`, name)
	return exists, err
}

// relationKind 查询指定对象在 pg_class 中的 relkind（空串表示不存在，'r'/'p' 为表/分区表，'S'/'v'/'i' 等为非表对象）。
func (pm *PnPartitionManager) relationKind(name string) (string, error) {
	if pm == nil || pm.db == nil {
		return "", errors.New("数据库连接为空")
	}
	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	kind, err := database.GetScalar[sql.NullString](ctx, pm.db, `SELECT relkind::text FROM pg_class WHERE oid = to_regclass($1)`, name)
	if database.IsNoRows(err) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return kind.String, nil
}

// EnsureBaseTableExists 确保基础表存在
func (pm *PnPartitionManager) EnsureBaseTableExists(tableName string) error {
	exists, err := pm.tableExists(tableName)
	if err != nil {
		return fmt.Errorf("检查基础表存在性失败: %w", err)
	}
	if !exists {
		return fmt.Errorf("基础表不存在: %s，请先创建基础表", tableName)
	}
	return nil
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
	_, err = pm.db.Exec(logCtx, logSQL, partitionName, tableName, time.Now())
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
	return database.Tx(ctx, pm.db, func(tx pgx.Tx) error {
		// 建分区要拿主表上最强的锁。主表正被一个没结束的事务占着（例如一个跑了很久的查询）时，这条语句排队等，
		// 它排队期间主表上新来的读写也都排在它后面。所以最多等 5 秒，等不到就放弃这一次：
		// 分区是提前几个月建的，下一轮再建来得及
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, createSQL)
		return err
	})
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
