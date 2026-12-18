package pnpartmgr

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/pony5551/PnWind/core/database"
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

// TestKeepMonthsConfig 验证默认保留月数（6 个月）、管理器级设置、按表覆盖、设 0 关闭及并发读写安全。
func TestKeepMonthsConfig(t *testing.T) {
	// nil 接收者防御
	var nilPM *PnPartitionManager
	nilPM.SetKeepMonths(3)
	if got := nilPM.GetKeepMonths("db_demo_partition"); got != 0 {
		t.Fatalf("nil 管理器 GetKeepMonths 应为 0，实际 %d", got)
	}
	if err := nilPM.SetTableKeepMonths("db_demo_partition", 3); err == nil {
		t.Fatal("nil 管理器 SetTableKeepMonths 应当报错")
	}

	// 新建实例默认保留 6 个月
	if DefaultKeepMonths != 6 {
		t.Fatalf("DefaultKeepMonths = %d，期望 6", DefaultKeepMonths)
	}
	pm := NewPnPartitionManager(nil)
	if got := pm.GetKeepMonths(""); got != DefaultKeepMonths {
		t.Fatalf("默认保留月数 = %d，期望 %d", got, DefaultKeepMonths)
	}
	if got := pm.GetKeepMonths("db_demo_partition"); got != 6 {
		t.Fatalf("未单独配置的表应使用默认保留月数 6，实际 %d", got)
	}

	// 管理器级修改、上限钳制与关闭（0 / 负数）
	pm.SetKeepMonths(12)
	if got := pm.GetKeepMonths("db_demo_partition"); got != 12 {
		t.Fatalf("SetKeepMonths(12) 后应为 12，实际 %d", got)
	}
	pm.SetKeepMonths(maxKeepMonths + 99)
	if got := pm.GetKeepMonths(""); got != maxKeepMonths {
		t.Fatalf("超过上限时应钳制为 %d，实际 %d", maxKeepMonths, got)
	}
	pm.SetKeepMonths(0)
	if got := pm.GetKeepMonths("db_demo_partition"); got != 0 {
		t.Fatalf("SetKeepMonths(0) 后应为 0，实际 %d", got)
	}
	pm.SetKeepMonths(-5)
	if got := pm.GetKeepMonths(""); got != 0 {
		t.Fatalf("SetKeepMonths(-5) 后应归 0，实际 %d", got)
	}

	// 按表单独配置：大小写折叠、schema 隔离、覆盖默认、单表设 0 永久保留
	pm.SetKeepMonths(DefaultKeepMonths)
	if err := pm.SetTableKeepMonths("DB_DEMO_PARTITION", 0); err != nil {
		t.Fatalf("SetTableKeepMonths 合法表名不应报错: %v", err)
	}
	if got := pm.GetKeepMonths("db_demo_partition"); got != 0 {
		t.Fatalf("单表设 0 应覆盖默认 6，实际 %d", got)
	}
	if got := pm.GetKeepMonths("public.db_demo_partition"); got != DefaultKeepMonths {
		t.Fatalf("不同 schema 写法不应误命中无 schema 配置，期望 %d，实际 %d", DefaultKeepMonths, got)
	}
	if err := pm.SetTableKeepMonths("PUBLIC.DB_DEMO_PARTITION", 3); err != nil {
		t.Fatalf("带 schema 表名设置不应报错: %v", err)
	}
	if got := pm.GetKeepMonths("public.db_demo_partition"); got != 3 {
		t.Fatalf("带 schema 单表配置应为 3，实际 %d", got)
	}
	if err := pm.SetTableKeepMonths("bad;table", 3); err == nil {
		t.Fatal("非法表名应被 SetTableKeepMonths 拒绝")
	}

	// 并发读写保留月数不应触发数据竞态
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				pm.SetKeepMonths((id + j) % 12)
				_ = pm.SetTableKeepMonths("db_demo_partition", j%6)
				_ = pm.GetKeepMonths("db_demo_partition")
				_ = pm.GetKeepMonths("")
			}
		}(i)
	}
	wg.Wait()
}

// TestCalcCutoffMonth 验证截止月份计算在跨年、月末 31 日、闰年等边界下的正确性。
func TestCalcCutoffMonth(t *testing.T) {
	cases := []struct {
		now        time.Time
		keepMonths int
		want       string
	}{
		// 2026-12 保留 6 个月：保留 2026-06..2026-12，早于 2026-06（<= 2026-05）清理
		{time.Date(2026, 12, 11, 3, 0, 0, 0, time.UTC), 6, "2026-06-01"},
		// 3 月 31 日减 1 个月：因先归月初 1 日，绝不发生 3-31 变 3-03 的漂移
		{time.Date(2026, 3, 31, 23, 59, 59, 0, time.UTC), 1, "2026-02-01"},
		// 跨年减 6 个月
		{time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), 6, "2025-08-01"},
		// 闰年 2 月 29 日减 12 个月
		{time.Date(2024, 2, 29, 12, 0, 0, 0, time.UTC), 12, "2023-02-01"},
	}
	for _, tc := range cases {
		got := calcCutoffMonth(tc.now, tc.keepMonths)
		if got.Format("2006-01-02") != tc.want {
			t.Errorf("calcCutoffMonth(%s, %d) = %s，期望 %s",
				tc.now.Format("2006-01-02"), tc.keepMonths, got.Format("2006-01-02"), tc.want)
		}
	}
}

// TestParseMonthlyPartitionMonth 验证按月分区名后缀严格解析，避免误删 DEFAULT、手工或非月度分区。
func TestParseMonthlyPartitionMonth(t *testing.T) {
	valid := map[string]string{
		"db_demo_partition_202501": "2025-01",
		"db_demo_partition_202612": "2026-12",
		"db_demo_partition_200002": "2000-02",
	}
	for name, want := range valid {
		got, ok := parseMonthlyPartitionMonth("db_demo_partition", name)
		if !ok || got.Format("2006-01") != want {
			t.Errorf("parseMonthlyPartitionMonth(%q) = (%s, %v)，期望 (%s, true)", name, got.Format("2006-01"), ok, want)
		}
	}

	ignored := []string{
		"db_demo_partition",
		"db_demo_partition_default",
		"db_demo_partition_manual",
		"db_demo_partition_202600",
		"db_demo_partition_202613",
		"db_demo_partition_20261",
		"db_demo_partition_20260101",
		"db_demo_partition_202601_bak",
		"db_demo_partition_2026ab",
		"other_table_202501",
		"DB_DEMO_PARTITION_202501",
	}
	for _, name := range ignored {
		if got, ok := parseMonthlyPartitionMonth("db_demo_partition", name); ok {
			t.Errorf("非标准月分区名 %q 不应匹配，实际解析出 %s", name, got.Format("2006-01"))
		}
	}
}

// TestIsRangePartitionBound 验证仅普通 RANGE 分区边界通过校验，显式排除 DEFAULT/LIST/HASH。
func TestIsRangePartitionBound(t *testing.T) {
	yes := []string{
		"FOR VALUES FROM ('2025-01-01') TO ('2025-02-01')",
		"FOR VALUES FROM ('2025-01-01 00:00:00+08') TO ('2025-02-01 00:00:00+08')",
		"  for values from ('2025-01-01') to ('2025-02-01') ",
	}
	for _, b := range yes {
		if !isRangePartitionBound(b) {
			t.Errorf("合法 RANGE 边界 %q 应当通过校验", b)
		}
	}

	no := []string{
		"",
		"DEFAULT",
		"default",
		"FOR VALUES IN (1, 2)",
		"FOR VALUES WITH (modulus 4, remainder 0)",
	}
	for _, b := range no {
		if isRangePartitionBound(b) {
			t.Errorf("非普通 RANGE 边界 %q 不应通过校验", b)
		}
	}
}

// TestCleanupParameterValidation 验证清理接口的参数校验、nil 保护与 0 月跳过行为。
func TestCleanupParameterValidation(t *testing.T) {
	var nilPM *PnPartitionManager
	if _, err := nilPM.CleanupExpiredPartitions("db_demo_partition"); err == nil {
		t.Fatal("nil 管理器调用 CleanupExpiredPartitions 应当报错")
	}
	if err := nilPM.CleanupExpiredPartitionsAll([]string{"db_demo_partition"}); err == nil {
		t.Fatal("nil 管理器调用 CleanupExpiredPartitionsAll 应当报错")
	}

	pm := NewPnPartitionManager(nil)

	// 非法表名、负数、多参均报错
	if _, err := pm.CleanupExpiredPartitions("bad;table", 6); err == nil {
		t.Fatal("非法表名应当报错")
	}
	if _, err := pm.CleanupExpiredPartitions("db_demo_partition", -1); err == nil {
		t.Fatal("负数 keepMonths 应当报错")
	}
	if _, err := pm.CleanupExpiredPartitions("db_demo_partition", 6, 3); err == nil {
		t.Fatal("传入多个 keepMonths 参数应当报错")
	}
	if err := pm.CleanupExpiredPartitionsAll([]string{"db_demo_partition"}, -1); err == nil {
		t.Fatal("CleanupExpiredPartitionsAll 负数 keepMonths 应当报错")
	}
	if err := pm.CleanupExpiredPartitionsAll([]string{"db_demo_partition"}, 6, 3); err == nil {
		t.Fatal("CleanupExpiredPartitionsAll 传入多个 keepMonths 参数应当报错")
	}

	// 显式传 0 直接跳过清理（无需访问数据库）
	res, err := pm.CleanupExpiredPartitions("db_demo_partition", 0)
	if err != nil {
		t.Fatalf("keepMonths=0 跳过清理不应报错: %v", err)
	}
	if res == nil || res.KeepMonths != 0 || len(res.DroppedPartitions) != 0 {
		t.Fatalf("keepMonths=0 返回结果异常: %+v", res)
	}

	// 单表设为 0 时省略参数也应跳过清理
	if err := pm.SetTableKeepMonths("db_demo_partition", 0); err != nil {
		t.Fatalf("SetTableKeepMonths 失败: %v", err)
	}
	if err := pm.CleanupExpiredPartitionsAll([]string{"db_demo_partition"}); err != nil {
		t.Fatalf("单表设 0 时 CleanupExpiredPartitionsAll 应跳过且不报错: %v", err)
	}
}

// TestCleanupExpiredPartitionsDB 在临时 schema 中实测 PostgreSQL 过期分区自动清理、保护规则与按表配置。
// 需要设置环境变量 PNWIND_TEST_DSN，未设置时自动跳过。
func TestCleanupExpiredPartitionsDB(t *testing.T) {
	rawDSN := os.Getenv("PNWIND_TEST_DSN")
	if rawDSN == "" {
		t.Skip("未设置 PNWIND_TEST_DSN，跳过数据库分区清理集成测试")
	}

	schema := fmt.Sprintf("tmp_pnpart_clean_%d", time.Now().UnixNano()%1_000_000_000)
	u, err := url.Parse(rawDSN)
	if err != nil {
		t.Fatal("PNWIND_TEST_DSN 格式非法（内容不输出）")
	}
	q := u.Query()
	if q.Get("sslmode") == "" {
		q.Set("sslmode", "disable")
	}
	q.Set("search_path", schema)
	u.RawQuery = q.Encode()

	ctx := context.Background()
	db, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal("打开数据库连接池失败（连接串不输出）")
	}
	t.Cleanup(func() { db.Close() })
	if err := db.Ping(ctx); err != nil {
		t.Fatal("连接测试数据库失败（连接串不输出）")
	}

	mustExec := func(sqlText string) {
		t.Helper()
		if _, err := db.Exec(ctx, sqlText); err != nil {
			t.Fatalf("执行 SQL 失败: %v\nSQL: %s", err, sqlText)
		}
	}

	mustExec("DROP SCHEMA IF EXISTS " + schema + " CASCADE")
	mustExec("CREATE SCHEMA " + schema)
	t.Cleanup(func() { _, _ = db.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schema+" CASCADE") })

	now := time.Now()
	monthAt := func(offset int) time.Time {
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC).AddDate(0, offset, 0)
	}
	partName := func(table string, offset int) string {
		return table + "_" + monthAt(offset).Format("200601")
	}
	createMonthPart := func(table string, offset int) {
		t.Helper()
		m := monthAt(offset)
		mustExec(fmt.Sprintf(
			`CREATE TABLE %s_%s PARTITION OF %s FOR VALUES FROM ('%s') TO ('%s')`,
			table, m.Format("200601"), table,
			m.Format("2006-01-02"), m.AddDate(0, 1, 0).Format("2006-01-02"),
		))
	}
	listChildren := func(table string) []string {
		t.Helper()
		names, err := database.SelectScalar[string](ctx, db, `
			SELECT c.relname FROM pg_inherits i
			JOIN pg_class c ON c.oid = i.inhrelid
			WHERE i.inhparent = $1::regclass
			ORDER BY c.relname ASC
		`, table)
		if err != nil {
			t.Fatalf("查询子分区失败: %v", err)
		}
		return names
	}

	const tableCols = `(
		order_no bigint NOT NULL,
		created_at timestamptz NOT NULL DEFAULT CURRENT_TIMESTAMP,
		created_date date NOT NULL DEFAULT CURRENT_DATE,
		PRIMARY KEY (order_no, created_date)
	) PARTITION BY RANGE (created_date)`

	pm := NewPnPartitionManager(db)

	// 1. 默认 6 个月自动清理：-8、-7 应被删除；-6..+2、DEFAULT、手工命名分区均保留
	mustExec("CREATE TABLE t_auto " + tableCols)
	for _, off := range []int{-8, -7, -6, -5, -1, 0, 1} {
		createMonthPart("t_auto", off)
	}
	mustExec("CREATE TABLE t_auto_default PARTITION OF t_auto DEFAULT")
	m9 := monthAt(-9)
	mustExec(fmt.Sprintf(
		`CREATE TABLE t_auto_manual PARTITION OF t_auto FOR VALUES FROM ('%s') TO ('%s')`,
		m9.Format("2006-01-02"), m9.AddDate(0, 1, 0).Format("2006-01-02"),
	))

	if err := pm.CheckPartitions("t_auto", 2, 1); err != nil {
		t.Fatalf("CheckPartitions(t_auto, 2, 1) 失败: %v", err)
	}
	got := listChildren("t_auto")
	for _, dropped := range []string{partName("t_auto", -8), partName("t_auto", -7)} {
		if slices.Contains(got, dropped) {
			t.Errorf("过期分区 %s 应已被默认 6 个月策略清理，当前分区: %v", dropped, got)
		}
	}
	for _, kept := range []string{
		partName("t_auto", -6), partName("t_auto", -5), partName("t_auto", -1),
		partName("t_auto", 0), partName("t_auto", 1), partName("t_auto", 2),
		"t_auto_default", "t_auto_manual",
	} {
		if !slices.Contains(got, kept) {
			t.Errorf("分区 %s 应保留，当前分区: %v", kept, got)
		}
	}

	// 2. 单表设为 0 关闭清理：再补一个 -10 分区，CheckPartitions 后仍保留
	if err := pm.SetTableKeepMonths("t_auto", 0); err != nil {
		t.Fatalf("SetTableKeepMonths 失败: %v", err)
	}
	createMonthPart("t_auto", -10)
	if err := pm.CheckPartitions("t_auto", 2, 1); err != nil {
		t.Fatalf("单表设 0 后 CheckPartitions 失败: %v", err)
	}
	if !slices.Contains(listChildren("t_auto"), partName("t_auto", -10)) {
		t.Errorf("单表设为 0 后不应删除 %s", partName("t_auto", -10))
	}

	// 3. 独立方法 CleanupExpiredPartitions 显式指定保留 3 个月
	res, err := pm.CleanupExpiredPartitions("t_auto", 3)
	if err != nil {
		t.Fatalf("CleanupExpiredPartitions(t_auto, 3) 失败: %v", err)
	}
	if len(res.DroppedPartitions) != 3 { // -10, -6, -5
		t.Errorf("期望删除 3 个过期分区（-10/-6/-5），实际删除 %v", res.DroppedPartitions)
	}
	got = listChildren("t_auto")
	if !slices.Contains(got, "t_auto_default") || !slices.Contains(got, "t_auto_manual") {
		t.Errorf("显式清理不应删除 DEFAULT 或手工命名分区，当前分区: %v", got)
	}

	// 4. keepMonths < checkPastMonths 冲突保护：设保留 1 个月但 checkPastMonths=3，不误删 -3/-2
	mustExec("CREATE TABLE t_guard " + tableCols)
	for _, off := range []int{-5, -4, -3, -2, -1, 0} {
		createMonthPart("t_guard", off)
	}
	if err := pm.SetTableKeepMonths("t_guard", 1); err != nil {
		t.Fatalf("SetTableKeepMonths(t_guard, 1) 失败: %v", err)
	}
	if err := pm.CheckPartitions("t_guard", 1, 3); err != nil {
		t.Fatalf("CheckPartitions(t_guard, 1, 3) 失败: %v", err)
	}
	gotGuard := listChildren("t_guard")
	for _, dropped := range []string{partName("t_guard", -5), partName("t_guard", -4)} {
		if slices.Contains(gotGuard, dropped) {
			t.Errorf("早于保护月数(3)的分区 %s 应被删除，当前: %v", dropped, gotGuard)
		}
	}
	for _, kept := range []string{partName("t_guard", -3), partName("t_guard", -2), partName("t_guard", -1), partName("t_guard", 0), partName("t_guard", 1)} {
		if !slices.Contains(gotGuard, kept) {
			t.Errorf("受 checkPastMonths(3) 保护的分区 %s 不应被误删，当前: %v", kept, gotGuard)
		}
	}

	// 5. 传统 INHERITS 继承表与已 DETACH 归档表不被误删
	mustExec("CREATE TABLE t_inh_p (id bigint)")
	mustExec(fmt.Sprintf("CREATE TABLE t_inh_p_%s () INHERITS (t_inh_p)", monthAt(-12).Format("200601")))
	resInh, err := pm.CleanupExpiredPartitions("t_inh_p", 1)
	if err != nil {
		t.Fatalf("传统继承表调用 CleanupExpiredPartitions 不应报错: %v", err)
	}
	if len(resInh.DroppedPartitions) != 0 || len(listChildren("t_inh_p")) != 1 {
		t.Errorf("传统继承子表不应被清理，删除=%v，剩余=%v", resInh.DroppedPartitions, listChildren("t_inh_p"))
	}

	// 已 DETACH 归档的表调用 execDropPartition 二次核验应跳过而不删除
	archiveName := partName("t_guard", -3)
	mustExec(fmt.Sprintf("ALTER TABLE t_guard DETACH PARTITION %s", archiveName))
	dropped, err := pm.execDropPartition(`"t_guard"`, schema, archiveName)
	if err != nil || dropped {
		t.Fatalf("已 DETACH 的归档表应跳过删除，实际 dropped=%v err=%v", dropped, err)
	}
	stillExists, err := database.GetScalar[bool](ctx, db, `SELECT to_regclass($1) IS NOT NULL`, archiveName)
	if err != nil || !stillExists {
		t.Fatalf("已 DETACH 的归档表 %s 应仍然存在，exists=%v err=%v", archiveName, stillExists, err)
	}
}
