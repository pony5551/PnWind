package database

import (
	"database/sql/driver"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

// StringArray 是适配 PostgreSQL text[] 列的字符串切片类型：
//   - 实现 pgtype.ArrayGetter：配合 pgx/v5/stdlib 走原生二进制数组编码，零文本往返；
//   - 实现 driver.Valuer 与 sql.Scanner：兼容标准 database/sql 文本协议及单元测试内存驱动；
//   - 底层类型为 []string：JSON 序列化与 go-playground/validator 校验均按普通切片处理。
type StringArray []string

// Dimensions 实现 pgtype.ArrayGetter。
func (a StringArray) Dimensions() []pgtype.ArrayDimension {
	if a == nil {
		return nil
	}
	if len(a) == 0 {
		return []pgtype.ArrayDimension{}
	}
	return []pgtype.ArrayDimension{{Length: int32(len(a)), LowerBound: 1}}
}

// Index 实现 pgtype.ArrayGetter。
func (a StringArray) Index(i int) any { return a[i] }

// IndexType 实现 pgtype.ArrayGetter。
func (a StringArray) IndexType() any { return "" }

// Value 实现 driver.Valuer，返回标准 PostgreSQL 数组文本字面量（nil 切片返回 SQL NULL）。
func (a StringArray) Value() (driver.Value, error) {
	if a == nil {
		return nil, nil
	}
	if len(a) == 0 {
		return "{}", nil
	}
	var b strings.Builder
	b.Grow(2 + len(a)*8)
	b.WriteByte('{')
	for i, s := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		writeQuotedArrayElem(&b, s)
	}
	b.WriteByte('}')
	return b.String(), nil
}

// Scan 实现 sql.Scanner，解析 PostgreSQL 返回的 text[] 文本表示。
func (a *StringArray) Scan(src any) error {
	if src == nil {
		*a = nil
		return nil
	}
	var raw string
	switch v := src.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	case []string:
		*a = append(StringArray(nil), v...)
		return nil
	case StringArray:
		*a = append(StringArray(nil), v...)
		return nil
	default:
		return fmt.Errorf("database.StringArray: 不支持的扫描源类型 %T", src)
	}
	elems, err := parsePGTextArray(raw)
	if err != nil {
		return err
	}
	*a = elems
	return nil
}

// Int64Array 是适配 PostgreSQL bigint[] 列的整型切片类型，同时实现 pgtype.ArrayGetter、driver.Valuer 与 sql.Scanner。
type Int64Array []int64

// Dimensions 实现 pgtype.ArrayGetter。
func (a Int64Array) Dimensions() []pgtype.ArrayDimension {
	if a == nil {
		return nil
	}
	if len(a) == 0 {
		return []pgtype.ArrayDimension{}
	}
	return []pgtype.ArrayDimension{{Length: int32(len(a)), LowerBound: 1}}
}

// Index 实现 pgtype.ArrayGetter。
func (a Int64Array) Index(i int) any { return a[i] }

// IndexType 实现 pgtype.ArrayGetter。
func (a Int64Array) IndexType() any { return int64(0) }

// Value 实现 driver.Valuer。
func (a Int64Array) Value() (driver.Value, error) {
	if a == nil {
		return nil, nil
	}
	if len(a) == 0 {
		return "{}", nil
	}
	var b strings.Builder
	b.Grow(2 + len(a)*6)
	b.WriteByte('{')
	for i, n := range a {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.FormatInt(n, 10))
	}
	b.WriteByte('}')
	return b.String(), nil
}

// Scan 实现 sql.Scanner。
func (a *Int64Array) Scan(src any) error {
	if src == nil {
		*a = nil
		return nil
	}
	switch v := src.(type) {
	case []int64:
		*a = append(Int64Array(nil), v...)
		return nil
	case Int64Array:
		*a = append(Int64Array(nil), v...)
		return nil
	}
	var raw string
	switch v := src.(type) {
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("database.Int64Array: 不支持的扫描源类型 %T", src)
	}
	elems, err := parsePGTextArray(raw)
	if err != nil {
		return err
	}
	out := make(Int64Array, len(elems))
	for i, s := range elems {
		n, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			return fmt.Errorf("database.Int64Array: 解析元素 %q 失败: %w", s, err)
		}
		out[i] = n
	}
	*a = out
	return nil
}

// Array 将常见 Go 切片转换为同时兼容 pgx/v5 原生编码与 database/sql 的 PostgreSQL 数组参数。
func Array(v any) any {
	switch a := v.(type) {
	case nil:
		return nil
	case StringArray:
		return a
	case *StringArray:
		if a == nil {
			return StringArray(nil)
		}
		return *a
	case []string:
		return StringArray(a)
	case *[]string:
		if a == nil {
			return StringArray(nil)
		}
		return StringArray(*a)
	case Int64Array:
		return a
	case *Int64Array:
		if a == nil {
			return Int64Array(nil)
		}
		return *a
	case []int64:
		return Int64Array(a)
	case *[]int64:
		if a == nil {
			return Int64Array(nil)
		}
		return Int64Array(*a)
	case []int:
		if a == nil {
			return Int64Array(nil)
		}
		out := make(Int64Array, len(a))
		for i, n := range a {
			out[i] = int64(n)
		}
		return out
	case []int32:
		if a == nil {
			return Int64Array(nil)
		}
		out := make(Int64Array, len(a))
		for i, n := range a {
			out[i] = int64(n)
		}
		return out
	default:
		return v
	}
}

// QuoteIdentifier 使用 pgx.Identifier 安全转义单个 PostgreSQL 标识符（表名/列名/模式名）。
func QuoteIdentifier(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

// QuoteLiteral 按 PostgreSQL 标准语法转义字符串字面量（处理单引号与反斜杠）。
func QuoteLiteral(s string) string {
	s = strings.ReplaceAll(s, "'", "''")
	if strings.Contains(s, `\`) {
		s = strings.ReplaceAll(s, `\`, `\\`)
		return " E'" + s + "'"
	}
	return "'" + s + "'"
}

// UniqueViolationConstraint 检测错误是否为 PostgreSQL 唯一约束冲突（SQLSTATE 23505），
// 命中时返回冲突约束/唯一索引名与 true。
func UniqueViolationConstraint(err error) (string, bool) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return pgErr.ConstraintName, true
	}
	return "", false
}

func writeQuotedArrayElem(b *strings.Builder, s string) {
	b.WriteByte('"')
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '"' || c == '\\' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	b.WriteByte('"')
}

// parsePGTextArray 解析 PostgreSQL 一维数组文本格式（例如 {a,"b,c","d\"e"} 或 {}）。
func parsePGTextArray(raw string) ([]string, error) {
	// 忽略可选维度前缀（如 [1:2]={a,b}）
	if strings.HasPrefix(raw, "[") {
		idx := strings.IndexByte(raw, '=')
		if idx < 0 {
			return nil, fmt.Errorf("database: 非法的 PostgreSQL 数组维度前缀: %q", raw)
		}
		raw = raw[idx+1:]
	}
	if len(raw) < 2 || raw[0] != '{' || raw[len(raw)-1] != '}' {
		return nil, fmt.Errorf("database: 非法的 PostgreSQL 数组文本格式: %q", raw)
	}
	inner := raw[1 : len(raw)-1]
	if inner == "" {
		return []string{}, nil
	}

	var out []string
	i := 0
	n := len(inner)
	for i < n {
		if inner[i] == '"' {
			// 带引号元素：支持 \" 与 \\ 转义
			i++
			var elem strings.Builder
			closed := false
			for i < n {
				c := inner[i]
				if c == '\\' {
					i++
					if i >= n {
						return nil, fmt.Errorf("database: PostgreSQL 数组转义不完整: %q", raw)
					}
					elem.WriteByte(inner[i])
					i++
					continue
				}
				if c == '"' {
					closed = true
					i++
					break
				}
				elem.WriteByte(c)
				i++
			}
			if !closed {
				return nil, fmt.Errorf("database: PostgreSQL 数组引号未闭合: %q", raw)
			}
			out = append(out, elem.String())
			if i < n {
				if inner[i] != ',' {
					return nil, fmt.Errorf("database: PostgreSQL 数组缺少分隔逗号: %q", raw)
				}
				i++
				if i == n {
					return nil, fmt.Errorf("database: PostgreSQL 数组末尾多余逗号: %q", raw)
				}
			}
		} else {
			// 非引号元素：读到下一个逗号或末尾
			start := i
			for i < n && inner[i] != ',' {
				i++
			}
			token := inner[start:i]
			if strings.EqualFold(token, "NULL") {
				out = append(out, "")
			} else {
				out = append(out, token)
			}
			if i < n {
				i++ // 跳过逗号
				if i == n {
					return nil, fmt.Errorf("database: PostgreSQL 数组末尾多余逗号: %q", raw)
				}
			}
		}
	}
	return out, nil
}
