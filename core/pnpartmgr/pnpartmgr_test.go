package pnpartmgr

import (
	"strings"
	"testing"
)

// TestParseAndQuoteTable 验证分区管理器表名白名单解析、大小写折叠、长度上限与 SQL 注入拦截。
func TestParseAndQuoteTable(t *testing.T) {
	cases := []struct {
		in       string
		month    string
		wantBase string
		wantPart string
		wantRaw  string
	}{
		{
			in:       "db_demo_partition",
			month:    "202612",
			wantBase: `"db_demo_partition"`,
			wantPart: `"db_demo_partition_202612"`,
			wantRaw:  "db_demo_partition_202612",
		},
		{
			// 兼容未加引号的大写标识符（PostgreSQL 未加引号表名默认折叠为小写）
			in:       "DB_DEMO_PARTITION",
			month:    "202612",
			wantBase: `"db_demo_partition"`,
			wantPart: `"db_demo_partition_202612"`,
			wantRaw:  "db_demo_partition_202612",
		},
		{
			in:       "public.db_demo_partition",
			month:    "202612",
			wantBase: `"public"."db_demo_partition"`,
			wantPart: `"public"."db_demo_partition_202612"`,
			wantRaw:  "public.db_demo_partition_202612",
		},
	}
	for _, tc := range cases {
		base, part, raw, err := parseAndQuoteTable(tc.in, tc.month)
		if err != nil {
			t.Errorf("parseAndQuoteTable(%q, %q) 不应报错: %v", tc.in, tc.month, err)
			continue
		}
		if base != tc.wantBase || part != tc.wantPart || raw != tc.wantRaw {
			t.Errorf("parseAndQuoteTable(%q, %q) = (%q, %q, %q)，期望 (%q, %q, %q)",
				tc.in, tc.month, base, part, raw, tc.wantBase, tc.wantPart, tc.wantRaw)
		}
	}

	badInputs := []string{
		"",
		"a.b.c",
		"db_demo; DROP TABLE db_sys_admin--",
		`public."bad"`,
		"123table",
		"public.123table",
		"db demo",
		// 拼接 _YYYYMM（7 字节）后超过 PostgreSQL 63 字节标识符上限
		strings.Repeat("a", 57),
	}
	for _, bad := range badInputs {
		if _, _, _, err := parseAndQuoteTable(bad, "202612"); err == nil {
			t.Errorf("恶意或非法表名 %q 应当被 parseAndQuoteTable 拒绝", bad)
		}
	}
}
