package database

import (
	"database/sql"
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestStringArrayPgxRoundTrip(t *testing.T) {
	cases := []struct {
		name string
		in   StringArray
	}{
		{"nil", nil},
		{"empty", StringArray{}},
		{"simple", StringArray{"r_Admin", "r_Ops"}},
		{"special", StringArray{"", "a,b", `c"d`, `e\f`, "{braces}", "NULL", "中文角色"}},
	}

	m := pgtype.NewMap()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, fmtCode := range []int16{pgtype.BinaryFormatCode, pgtype.TextFormatCode} {
				buf, err := m.Encode(pgtype.TextArrayOID, fmtCode, tc.in, nil)
				if err != nil {
					t.Fatalf("pgx Encode(format=%d) 失败: %v", fmtCode, err)
				}
				if tc.in == nil && buf != nil {
					t.Fatalf("nil 数组编码期望 nil，实际 %x", buf)
				}
				if tc.in != nil && buf == nil {
					t.Fatalf("非 nil 数组编码不应为 nil")
				}
				var scanned StringArray
				if err := m.Scan(pgtype.TextArrayOID, fmtCode, buf, &scanned); err != nil {
					t.Fatalf("pgx Scan(format=%d) 失败: %v", fmtCode, err)
				}
				if tc.in == nil {
					if scanned != nil {
						t.Fatalf("nil 扫描结果期望 nil，实际 %#v", scanned)
					}
				} else if !slices.Equal(tc.in, scanned) {
					t.Fatalf("往返不一致(format=%d): got=%#v want=%#v", fmtCode, scanned, tc.in)
				}
			}
		})
	}
}

func TestInt64ArrayPgxRoundTrip(t *testing.T) {
	in := Int64Array{1, 42, -7, 9007199254740993}
	m := pgtype.NewMap()

	for _, fmtCode := range []int16{pgtype.BinaryFormatCode, pgtype.TextFormatCode} {
		buf, err := m.Encode(pgtype.Int8ArrayOID, fmtCode, in, nil)
		if err != nil {
			t.Fatalf("pgx Encode(Int8ArrayOID, format=%d) 失败: %v", fmtCode, err)
		}
		var out Int64Array
		if err := m.Scan(pgtype.Int8ArrayOID, fmtCode, buf, &out); err != nil {
			t.Fatalf("pgx Scan(Int8ArrayOID, format=%d) 失败: %v", fmtCode, err)
		}
		if !slices.Equal(in, out) {
			t.Fatalf("Int64Array 往返不一致(format=%d): got=%v want=%v", fmtCode, out, in)
		}
		if _, err := m.Encode(pgtype.Int8ArrayOID, fmtCode, Int64Array{}, nil); err != nil {
			t.Fatalf("pgx Encode(empty Int64Array, format=%d) 失败: %v", fmtCode, err)
		}
	}
}

func TestArrayDispatcherAndHelpers(t *testing.T) {
	if got, ok := Array([]string{"a"}).(StringArray); !ok || !slices.Equal(got, []string{"a"}) {
		t.Fatalf("Array([]string) 结果异常: %#v", got)
	}
	if got, ok := Array([]string(nil)).([]string); !ok || got == nil || len(got) != 0 {
		t.Fatalf("Array(nil []string) 应归一化为非 nil 空切片，实际: %#v", got)
	}
	if got, ok := Array([]int64{1, 2}).(Int64Array); !ok || !slices.Equal(got, []int64{1, 2}) {
		t.Fatalf("Array([]int64) 结果异常: %#v", got)
	}
	if got, ok := Array([]int{3, 4}).([]int64); !ok || !slices.Equal(got, []int64{3, 4}) {
		t.Fatalf("Array([]int) 应转为 []int64，实际: %#v", got)
	}
	if got := QuoteIdentifier(`dept"name`); got != `"dept""name"` {
		t.Fatalf("QuoteIdentifier 结果异常: %q", got)
	}
	if got := QuoteLiteral(`o'brien`); got != `'o''brien'` {
		t.Fatalf("QuoteLiteral 单引号转义异常: %q", got)
	}
	if got := QuoteLiteral(`a\b'c`); got != ` E'a\\b''c'` {
		t.Fatalf("QuoteLiteral 反斜杠转义异常: %q", got)
	}

	if !IsNoRows(pgx.ErrNoRows) || !IsNoRows(sql.ErrNoRows) || !IsNoRows(fmt.Errorf("wrap: %w", pgx.ErrNoRows)) {
		t.Fatal("IsNoRows 应同时识别 pgx.ErrNoRows 与 sql.ErrNoRows")
	}

	wrapped := fmt.Errorf("wrap: %w", &pgconn.PgError{Code: "23505", ConstraintName: "db_sys_dept_name_key"})
	if name, ok := UniqueViolationConstraint(wrapped); !ok || name != "db_sys_dept_name_key" {
		t.Fatalf("UniqueViolationConstraint 未正确识别: name=%q ok=%v", name, ok)
	}
	other := &pgconn.PgError{Code: "23503", ConstraintName: "fk_other"}
	if _, ok := UniqueViolationConstraint(other); ok {
		t.Fatal("非 23505 错误不应被误判为唯一冲突")
	}
	if !IsRetryable(&pgconn.PgError{Code: "40001"}) || !IsRetryable(&pgconn.PgError{Code: "40P01"}) {
		t.Fatal("IsRetryable 应识别 40001 与 40P01")
	}
	if IsRetryable(other) {
		t.Fatal("非并发冲突 SQLSTATE 不应判定为可重试")
	}
}
