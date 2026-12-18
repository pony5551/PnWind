// 文件职责（retention.go）：按保留期自动清理过期按月叶子分区（含二次挂载校验、lock_timeout=5s 独立事务与无 CASCADE 安全删表）。
package pnpartmgr

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"

	"github.com/jackc/pgx/v5"
)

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

	return database.Select[childPartitionRow](ctx, pm.db, `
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

	dropped := false
	err := database.Tx(ctx, pm.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
			return err
		}

		stillAttached, err := database.GetScalar[bool](ctx, tx, `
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
			return err
		}
		if !stillAttached {
			return nil
		}

		quotedChild := database.QuoteIdentifier(childSchema) + "." + database.QuoteIdentifier(childName)
		if _, err = tx.Exec(ctx, "DROP TABLE IF EXISTS "+quotedChild); err != nil {
			return err
		}
		dropped = true
		return nil
	})
	return dropped, err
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
