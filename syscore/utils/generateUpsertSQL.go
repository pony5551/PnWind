package utils

import (
	"fmt"
	"slices"
	"strings"

	log "github.com/pony5551/PnWind/core/pnlogrus"
)

// BuildUpsertSQL 安全构造 PostgreSQL INSERT ... ON CONFLICT ... DO UPDATE 语句。
// tableName: 表名
// fields: 表中所有字段按顺序排列，fields 参数只用于排序，实际使用的字段来自 data
// data: 包含要插入/更新的数据的 map，键是字段名，值是字段值
// primaryKeys: 主键字段列表
// excludeFromUpdate: 在 UPDATE 部分排除的字段列表（通常是主键或不应更新的字段）
// totalFields: 需要在 UPDATE 部分进行累加的字段列表（例如计数器字段）
// 所有表名、列名与主键列均须通过 QuoteIdent 白名单校验并用双引号转义，防止动态标识符 SQL 注入；
// 若没有有效字段或没有可更新字段，返回明确错误而不是拼出非法 SQL。
func BuildUpsertSQL(
	tableName string,
	fields []string,
	data map[string]interface{},
	primaryKeys []string,
	excludeFromUpdate []string,
	totalFields []string,
) (string, error) {
	if len(data) == 0 {
		return "", fmt.Errorf("upsert 数据不能为空")
	}
	if len(primaryKeys) == 0 {
		return "", fmt.Errorf("upsert 主键列表不能为空")
	}
	quotedTable, err := QuoteIdent(tableName)
	if err != nil {
		return "", err
	}

	quotedPKs := make([]string, 0, len(primaryKeys))
	for _, pk := range primaryKeys {
		qpk, err := QuoteIdent(pk)
		if err != nil {
			return "", err
		}
		quotedPKs = append(quotedPKs, qpk)
	}

	// 创建有序的字段集合：按照 fields 中的顺序遍历字段，但只使用 data 中存在的字段；
	// 如果 data 中有 fields 中不存在的字段，我们不处理它们，确保只处理 fields 中列出的顺序。
	orderedFields := make([]string, 0, len(fields))
	for _, field := range fields {
		v, exists := data[field]
		if !exists {
			continue
		}
		if strValue, ok := v.(string); ok {
			// 字符串为空串时跳过（保持“空串不覆盖原有值”的既有约定）
			if strValue == "" {
				continue
			}
		}
		orderedFields = append(orderedFields, field)
	}
	if len(orderedFields) == 0 {
		return "", fmt.Errorf("upsert 无可写入字段")
	}

	// Build the INSERT and UPDATE parts（跳过 primaryKeys 与 excludeFromUpdate 中的列）
	fieldNames := make([]string, 0, len(orderedFields))
	placeholders := make([]string, 0, len(orderedFields))
	updateFields := make([]string, 0, len(orderedFields))

	for _, field := range orderedFields {
		qField, err := QuoteIdent(field)
		if err != nil {
			return "", err
		}
		fieldNames = append(fieldNames, qField)
		placeholders = append(placeholders, ":"+field)

		if slices.Contains(primaryKeys, field) || slices.Contains(excludeFromUpdate, field) {
			continue
		}
		if slices.Contains(totalFields, field) {
			updateFields = append(updateFields, fmt.Sprintf("%s = %s.%s + EXCLUDED.%s", qField, quotedTable, qField, qField))
		} else {
			updateFields = append(updateFields, fmt.Sprintf("%s = EXCLUDED.%s", qField, qField))
		}
	}
	if len(updateFields) == 0 {
		return "", fmt.Errorf("upsert 无可更新字段")
	}

	// Construct the complete SQL statement
	sql := fmt.Sprintf(`
INSERT INTO %s (
	%s
) VALUES (
	%s
) ON CONFLICT (%s) DO UPDATE SET
	%s;`,
		quotedTable,
		strings.Join(fieldNames, ",\n\t"),
		strings.Join(placeholders, ",\n\t"),
		strings.Join(quotedPKs, ", "),
		strings.Join(updateFields, ",\n\t"))

	return sql, nil
}

// GenerateUpsertSQL generates an INSERT ... ON CONFLICT ... DO UPDATE statement（兼容既有返回签名）。
// tableName: 表名
// fields: 表中所有字段按顺序排列, fields参数只用于排序，实际使用的字段来自data
// data: 包含要插入/更新的数据的 map，键是字段名，值是字段值
// primaryKeys: 主键字段列表
// excludeFromUpdate: 在 UPDATE 部分排除的字段列表（通常是主键或不应更新的字段）
// totalFields: 需要在 UPDATE 部分进行累加的字段列表（例如计数器字段）
// 所有标识符均强制经过 QuoteIdent 校验，校验失败时记错误日志并返回空串。
func GenerateUpsertSQL(
	tableName string,
	fields []string,
	data map[string]interface{},
	primaryKeys []string,
	excludeFromUpdate []string,
	totalFields []string,
) string {
	sql, err := BuildUpsertSQL(tableName, fields, data, primaryKeys, excludeFromUpdate, totalFields)
	if err != nil {
		log.Errorf("GenerateUpsertSQL 构造失败: %v", err)
		return ""
	}
	return sql
}

// GenerateUpsertSQLEx generates an INSERT ... ON CONFLICT ... DO UPDATE statement（不带累加字段，兼容既有返回签名）。
// tableName: 表名
// fields: 表中所有字段按顺序排列, fields参数只用于排序，实际使用的字段来自data
// data: 包含要插入/更新的数据的 map，键是字段名，值是字段值
// primaryKeys: 主键字段列表
// excludeFromUpdate: 在 UPDATE 部分排除的字段列表（通常是主键或不应更新的字段）
func GenerateUpsertSQLEx(
	tableName string,
	fields []string,
	data map[string]interface{},
	primaryKeys []string,
	excludeFromUpdate []string,
) string {
	return GenerateUpsertSQL(tableName, fields, data, primaryKeys, excludeFromUpdate, nil)
}
