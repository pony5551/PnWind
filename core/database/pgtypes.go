// 文件职责：PostgreSQL 原生切片数组类型别名、标识符/字面量转义与 SQLSTATE 错误归类原语。
package database

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// StringArray 与 Int64Array 为原生 Go 切片的类型别名：
// pgx/v5 直接按 PostgreSQL 原生二进制数组协议读写 []string 与 []int64，零文本往返、零反射包装，
// 同时天然兼容 JSON 序列化与 go-playground/validator 切片规则。
type (
	StringArray = []string
	Int64Array  = []int64
)

// Array 将常见 Go 整型/字符串切片归一化为 pgx/v5 可直接编码的原生 PostgreSQL 数组切片。
// 注意：nil 类型的切片会归一化为空切片（写入 PostgreSQL '{}' 而非 SQL NULL），
// 既避免写入 NOT NULL 数组列时触发 23502 约束错误，也避免 NOT (col = ANY($1)) 退化为三值逻辑 UNKNOWN。
func Array(v any) any {
	switch a := v.(type) {
	case nil:
		return nil
	case []string:
		if a == nil {
			return []string{}
		}
		return a
	case *[]string:
		if a == nil || *a == nil {
			return []string{}
		}
		return *a
	case []int64:
		if a == nil {
			return []int64{}
		}
		return a
	case *[]int64:
		if a == nil || *a == nil {
			return []int64{}
		}
		return *a
	case []int:
		out := make([]int64, len(a))
		for i, n := range a {
			out[i] = int64(n)
		}
		return out
	case []int32:
		out := make([]int64, len(a))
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

// IsNoRows 统一判断错误是否为查无记录（兼容原生 pgx.ErrNoRows 与标准库 sql.ErrNoRows）。
func IsNoRows(err error) bool {
	return errors.Is(err, pgx.ErrNoRows) || errors.Is(err, sql.ErrNoRows)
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

// IsRetryable 判断错误是否为 PostgreSQL 可安全重试的并发事务冲突：
//   - 40001：serialization_failure（序列化隔离冲突）
//   - 40P01：deadlock_detected（数据库检测到死锁）
//
// 供高并发 API 写路径配合退避重试使用。
func IsRetryable(err error) bool {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return false
	}
	return pgErr.Code == "40001" || pgErr.Code == "40P01"
}
