// 文件职责（ident.go）：分区表标识符安全校验/双引号转义、保留月数与截止月份计算、
// 标准按月分区名（<tableLower>_YYYYMM）及 RANGE 边界表达式解析。
package pnpartmgr

import (
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/database"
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
