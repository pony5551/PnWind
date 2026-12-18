// 文件职责（inspect.go）：分区元数据递归查询（GetPartitions）、体积/行数汇总统计（GetPartitionStats）与可读树形打印格式化工具。
package pnpartmgr

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
)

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

	if pm == nil || pm.db == nil {
		return nil, fmt.Errorf("数据库连接为空")
	}

	ctx, cancel := context.WithTimeout(context.Background(), partQueryTimeout)
	defer cancel()
	rows, err := pm.db.Query(ctx, query, args...)
	if err != nil {
		log.Errorf("SQL查询失败: %v", err)
		return nil, fmt.Errorf("查询分区信息失败: %w", err)
	}
	defer rows.Close()

	var partitions []PartitionInfo
	for rows.Next() {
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

		indent := strings.Repeat("  ", max(part.Level, 0))

		icon := "📄"
		if part.RelationType == "分区表" || part.RelationType == "子分区表" {
			icon = "📂"
		}

		fmt.Printf("%s%s %s.%s (%s, 层级: %d)\n",
			indent, icon, part.ChildSchema, part.ChildName,
			part.RelationType, part.Level)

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
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 1000000:
		return fmt.Sprintf("%.1fK", float64(n)/1000)
	case n < 1000000000:
		return fmt.Sprintf("%.1fM", float64(n)/1000000)
	default:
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
	partitionCount, err := database.GetScalar[int](ctx, pm.db, `
		SELECT COUNT(*) FROM pg_inherits i
		WHERE i.inhparent = to_regclass($1)
	`, tableName)
	if err != nil {
		return nil, err
	}
	stats["partition_count"] = partitionCount

	// 获取最近创建的分区
	latestPartition, err := database.GetScalar[string](ctx, pm.db, `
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
	totalSize, err := database.GetScalar[string](ctx, pm.db, `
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
