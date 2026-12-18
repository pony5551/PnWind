package database

import (
	"fmt"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
)

func TestStringArrayValueScanAndPgxEncode(t *testing.T) {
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
			val, err := tc.in.Value()
			if err != nil {
				t.Fatalf("Value() 失败: %v", err)
			}
			var scanned StringArray
			if err := scanned.Scan(val); err != nil {
				t.Fatalf("Scan(%v) 失败: %v", val, err)
			}
			if tc.in == nil {
				if scanned != nil {
					t.Fatalf("nil 扫描结果期望 nil，实际 %#v", scanned)
				}
			} else if !slices.Equal(tc.in, scanned) {
				t.Fatalf("往返不一致: got=%#v want=%#v", scanned, tc.in)
			}

			// 验证 pgx 原生 BinaryFormatCode 与 TextFormatCode 均可正常编码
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
			}
		})
	}
}

func TestInt64ArrayValueScanAndPgxEncode(t *testing.T) {
	in := Int64Array{1, 42, -7, 9007199254740993}
	val, err := in.Value()
	if err != nil {
		t.Fatalf("Value() 失败: %v", err)
	}
	if val != "{1,42,-7,9007199254740993}" {
		t.Fatalf("意外字面量: %v", val)
	}
	var out Int64Array
	if err := out.Scan(val); err != nil {
		t.Fatalf("Scan 失败: %v", err)
	}
	if !slices.Equal(in, out) {
		t.Fatalf("Int64Array 往返不一致: got=%v want=%v", out, in)
	}

	m := pgtype.NewMap()
	for _, fmtCode := range []int16{pgtype.BinaryFormatCode, pgtype.TextFormatCode} {
		if _, err := m.Encode(pgtype.Int8ArrayOID, fmtCode, in, nil); err != nil {
			t.Fatalf("pgx Encode(Int8ArrayOID, format=%d) 失败: %v", fmtCode, err)
		}
		if _, err := m.Encode(pgtype.Int8ArrayOID, fmtCode, Int64Array{}, nil); err != nil {
			t.Fatalf("pgx Encode(empty Int64Array, format=%d) 失败: %v", fmtCode, err)
		}
	}
}

func TestArrayDispatcherAndHelpers(t *testing.T) {
	if _, ok := Array([]string{"a"}).(StringArray); !ok {
		t.Fatal("Array([]string) 应返回 StringArray")
	}
	if _, ok := Array([]int64{1, 2}).(Int64Array); !ok {
		t.Fatal("Array([]int64) 应返回 Int64Array")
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

	wrapped := fmt.Errorf("wrap: %w", &pgconn.PgError{Code: "23505", ConstraintName: "db_sys_dept_name_key"})
	if name, ok := UniqueViolationConstraint(wrapped); !ok || name != "db_sys_dept_name_key" {
		t.Fatalf("UniqueViolationConstraint 未正确识别: name=%q ok=%v", name, ok)
	}
	other := &pgconn.PgError{Code: "23503", ConstraintName: "fk_other"}
	if _, ok := UniqueViolationConstraint(other); ok {
		t.Fatal("非 23505 错误不应被误判为唯一冲突")
	}
}
