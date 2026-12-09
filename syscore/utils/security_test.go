package utils

import (
	"context"
	"crypto/md5"
	"database/sql"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysmgr/models"

	"golang.org/x/crypto/bcrypt"
)

// TestQuoteIdentAndUpsertSQL 验证 SQL 标识符白名单校验与 BuildUpsertSQL 防注入能力。
func TestQuoteIdentAndUpsertSQL(t *testing.T) {
	valid := []string{"id", "user_id", "db_sys_admin", "_tmp1", "A1_b2"}
	for _, id := range valid {
		q, err := QuoteIdent(id)
		if err != nil {
			t.Errorf("合法标识符 %q 不应报错: %v", id, err)
		}
		if q != `"`+id+`"` {
			t.Errorf("QuoteIdent(%q) = %q，期望 %q", id, q, `"`+id+`"`)
		}
	}

	malicious := []string{
		"",
		"1abc",
		"users; DROP TABLE db_sys_admin--",
		"col\" OR 1=1--",
		"schema.table",
		"col name",
		strings.Repeat("a", 64),
	}
	for _, bad := range malicious {
		if _, err := QuoteIdent(bad); err == nil {
			t.Errorf("恶意或非法标识符 %q 应当被 QuoteIdent 拒绝", bad)
		}
	}

	// BuildUpsertSQL 合法生成与冲突子句校验
	sqlStr, err := BuildUpsertSQL("db_sys_role", []string{"id", "code", "name"}, map[string]any{"id": 1, "code": "r1", "name": "角色"}, []string{"id"}, []string{"id"}, nil)
	if err != nil {
		t.Fatalf("合法 BuildUpsertSQL 不应报错: %v", err)
	}
	if !strings.Contains(sqlStr, `INSERT INTO "db_sys_role"`) || !strings.Contains(sqlStr, `ON CONFLICT ("id") DO UPDATE SET`) {
		t.Fatalf("生成的 Upsert SQL 不符合预期: %s", sqlStr)
	}

	// 恶意表名/列名/冲突列必须被拒绝
	if _, err := BuildUpsertSQL("db_sys_role; DROP TABLE x--", []string{"id", "name"}, map[string]any{"id": 1, "name": "a"}, []string{"id"}, []string{"id"}, nil); err == nil {
		t.Fatal("恶意表名应当被 BuildUpsertSQL 拒绝")
	}
	if _, err := BuildUpsertSQL("db_sys_role", []string{"id", "name; --"}, map[string]any{"id": 1, "name; --": "a"}, []string{"id"}, []string{"id"}, nil); err == nil {
		t.Fatal("恶意列名应当被 BuildUpsertSQL 拒绝")
	}
	if _, err := BuildUpsertSQL("db_sys_role", []string{"id"}, map[string]any{}, []string{"id"}, nil, nil); err == nil {
		t.Fatal("空数据集合应当被 BuildUpsertSQL 拒绝")
	}

	// 已废弃的字符串拼接工具仍需正确转义单引号
	escaped1 := CodesSliceToStr([]any{"normal", "a' OR '1'='1"})
	if strings.Contains(escaped1, "'a' OR '1'='1'") || !strings.Contains(escaped1, "'a'' OR ''1''=''1'") {
		t.Fatalf("CodesSliceToStr 转义格式异常: %s", escaped1)
	}
	escaped2 := IdsSliceToStrV2([]string{"normal", "a' OR '1'='1"})
	if strings.Contains(escaped2, "'a' OR '1'='1'") || !strings.Contains(escaped2, "'a'' OR ''1''=''1'") {
		t.Fatalf("IdsSliceToStrV2 转义格式异常: %s", escaped2)
	}
}

// TestDbInsertAndUpdateValidation 验证 DbInsert/DbUpdate 在落库前拒绝空数据、空条件与非法标识符。
func TestDbInsertAndUpdateValidation(t *testing.T) {
	if _, err := DbInsert(nil, "db_sys_admin", map[string]any{"user_id": "a"}); err == nil {
		t.Fatal("nil db 应报错")
	}
	if _, err := DbInsert(nil, "bad;table", map[string]any{"id": 1}); err == nil {
		t.Fatal("非法表名应报错")
	}
	if _, err := DbUpdate(nil, "db_sys_admin", map[string]any{}, map[string]any{"id": 1}); err == nil {
		t.Fatal("空更新数据应报错")
	}
	if _, err := DbUpdate(nil, "db_sys_admin", map[string]any{"name": "x"}, map[string]any{}); err == nil {
		t.Fatal("空 WHERE 条件应报错（防止全表误更新）")
	}
}

// TestPasswordBcryptAndLegacyUpgrade 验证 bcrypt 哈希、旧 MD5 兼容升级及 Pass-the-Hash 防护。
func TestPasswordBcryptAndLegacyUpgrade(t *testing.T) {
	// 1. 新口令使用 bcrypt 哈希，验证通过且无需升级
	hash, err := HashPassword("client-3xmd5-digest-value")
	if err != nil {
		t.Fatalf("HashPassword 失败: %v", err)
	}
	if !strings.HasPrefix(hash, "$2a$") && !strings.HasPrefix(hash, "$2b$") {
		t.Fatalf("期望 bcrypt 哈希前缀，实际: %q", hash)
	}
	ok, needUpgrade := VerifyPassword(hash, "client-3xmd5-digest-value")
	if !ok || needUpgrade {
		t.Fatalf("bcrypt 校验应通过且无需升级，got ok=%v needUpgrade=%v", ok, needUpgrade)
	}
	// 错误口令或直接拿库里的 bcrypt 哈希重放（Pass-the-Hash）均必须失败
	if ok, _ := VerifyPassword(hash, "wrong-password"); ok {
		t.Fatal("错误口令不应通过校验")
	}
	if ok, _ := VerifyPassword(hash, hash); ok {
		t.Fatal("直接提交 bcrypt 存储串不应通过 Pass-the-Hash 校验")
	}

	// 2. 兼容存量 32 位十六进制 MD5 口令并提示自动升级
	sum := md5.Sum([]byte("legacy-secret"))
	legacyMD5 := hex.EncodeToString(sum[:])
	ok, needUpgrade = VerifyPassword(legacyMD5, legacyMD5)
	if !ok || !needUpgrade {
		t.Fatalf("存量 32 位 MD5 应校验通过并标记 needUpgrade=true，got ok=%v needUpgrade=%v", ok, needUpgrade)
	}
	if ok, _ := VerifyPassword(legacyMD5, "other"); ok {
		t.Fatal("不匹配的 MD5 口令不应通过")
	}

	// 3. 初始默认口令识别（兼容存量 MD5 与新 bcrypt 种子）
	if !IsDefaultSeedPassword(defaultSeedAdminHash) {
		t.Fatal("应识别存量默认种子 MD5")
	}
	seedBcrypt, err := bcrypt.GenerateFromPassword([]byte(defaultSeedAdminHash), bcrypt.MinCost)
	if err != nil {
		t.Fatalf("生成测试 bcrypt 失败: %v", err)
	}
	if !IsDefaultSeedPassword(string(seedBcrypt)) {
		t.Fatal("应识别 bcrypt 封装后的初始默认口令")
	}
	if IsDefaultSeedPassword(hash) {
		t.Fatal("自定义口令不应被误判为默认种子口令")
	}

	// 4. 随机口令长度与非空性
	rnd, err := RandomPassword(16)
	if err != nil || len(rnd) != 16 {
		t.Fatalf("RandomPassword(16) 失败: len=%d err=%v", len(rnd), err)
	}
}

// TestDataScopeClauseAndCheck 验证无 ORM 部门隔离条件自带外层括号与参数绑定，且校验部门越权。
func TestDataScopeClauseAndCheck(t *testing.T) {
	unrestricted := &DataScope{UserId: "superadmin", IsSuperAdmin: true, Unrestricted: true}
	if !CheckDeptInScope(unrestricted, 999) {
		t.Fatal("Unrestricted 范围应允许访问任意部门")
	}
	params := map[string]any{}
	clause, err := ScopeDeptClause(unrestricted, "dept_id", params)
	if err != nil || clause != "" {
		t.Fatalf("Unrestricted 不应附加额外 WHERE 条件，got %q err=%v", clause, err)
	}

	limited := &DataScope{UserId: "mgr1", DeptId: 10, AllowedDeptIDs: []int64{10, 11, 12}}
	if !CheckDeptInScope(limited, 11) {
		t.Fatal("下级部门 11 应在允许范围内")
	}
	if CheckDeptInScope(limited, 99) {
		t.Fatal("跨部门 99 不应在允许范围内")
	}
	clause, err = ScopeDeptClause(limited, "dept_id", params)
	if err != nil {
		t.Fatalf("ScopeDeptClause 失败: %v", err)
	}
	if clause != ` AND ("dept_id" = ANY(:_scope_dept_ids))` {
		t.Fatalf("生成的隔离条件缺少外层括号或格式不符: %q", clause)
	}
	if _, ok := params["_scope_dept_ids"]; !ok {
		t.Fatal("ScopeDeptClause 未将 _scope_dept_ids 写入参数表")
	}
	if _, err := ScopeDeptClause(limited, "dept_id; DROP TABLE x", params); err == nil {
		t.Fatal("恶意列名应当被 ScopeDeptClause 拒绝")
	}
}

// TestIsSuperAdminRequiresAdminUserType 验证双用户模型下仅 user_type=1（管理员）且 user_id=superadmin 被视为超级管理员，
// 防止普通用户（user_type=2）同名绕过后台 RBAC 保护。
func TestIsSuperAdminRequiresAdminUserType(t *testing.T) {
	adminSuper := &pncontext.PnContext{TokenList: &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: SuperAdminUserID}}
	if !IsSuperAdmin(adminSuper) {
		t.Fatal("管理员通道 superadmin 应识别为超级管理员")
	}
	userSameID := &pncontext.PnContext{TokenList: &models.SysTokenList{UserType: models.UserTypeUser, UserId: SuperAdminUserID}}
	if IsSuperAdmin(userSameID) {
		t.Fatal("普通用户通道即使 user_id=superadmin 也不得被识别为超级管理员")
	}
	adminOther := &pncontext.PnContext{TokenList: &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: "admin2"}}
	if IsSuperAdmin(adminOther) {
		t.Fatal("非 superadmin 管理员不应识别为超级管理员")
	}
	if IsSuperAdmin(nil) || IsSuperAdmin(&pncontext.PnContext{}) {
		t.Fatal("空上下文或空令牌不应识别为超级管理员")
	}
}

type stubTrustedExecer struct {
	queries []string
	args    [][]any
}

func (s *stubTrustedExecer) ExecContext(_ context.Context, query string, args ...any) (sql.Result, error) {
	s.queries = append(s.queries, query)
	s.args = append(s.args, args)
	return nil, nil
}

// TestDropAdminTrustedByIDs 验证 DropAdminTrustedByIDs 空切片短路与参数化删除语句（REQ-07）。
func TestDropAdminTrustedByIDs(t *testing.T) {
	execer := &stubTrustedExecer{}
	if err := DropAdminTrustedByIDs(context.Background(), execer); err != nil {
		t.Fatalf("空 ids 不应报错: %v", err)
	}
	if len(execer.queries) != 0 {
		t.Fatalf("空 ids 不应执行 SQL，实际执行 %d 次", len(execer.queries))
	}

	if err := DropAdminTrustedByIDs(context.Background(), execer, 10, 20); err != nil {
		t.Fatalf("DropAdminTrustedByIDs 失败: %v", err)
	}
	if len(execer.queries) != 1 || !strings.Contains(execer.queries[0], "DELETE FROM db_sys_trusted") || !strings.Contains(execer.queries[0], "ANY($1)") {
		t.Fatalf("生成的 SQL 不符合预期: %v", execer.queries)
	}
}
