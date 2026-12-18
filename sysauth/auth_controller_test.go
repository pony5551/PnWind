// 文件职责：测试认证控制器的辅助函数与限流锁定审计节流保护（REQ-04）。
package sysauth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestTruncateRunes 验证审计 user_id 按 UTF-8 字符安全截断至 <=50 字符，不破坏多字节中文。
func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("superadmin", 50); got != "superadmin" {
		t.Fatalf("短串不应被修改: %q", got)
	}
	longASCII := strings.Repeat("a", 80)
	if got := truncateRunes(longASCII, 50); len(got) != 50 {
		t.Fatalf("期望截断至 50 字节，实际 %d", len(got))
	}
	longCN := strings.Repeat("中", 60)
	if got := truncateRunes(longCN, 50); len([]rune(got)) != 50 {
		t.Fatalf("期望截断至 50 个汉字，实际 %d", len([]rune(got)))
	}
}

// TestPageLoginLockoutAuditThrottled 验证 REQ-04 验收条件：
// 管理员触发限流锁定后连续发送 100 次被拒登录请求，db_sys_logopt 审计落库次数受限（至多 1 次，而非 100 次）。
func TestPageLoginLockoutAuditThrottled(t *testing.T) {
	savedGuard := authservice.DefaultAdminLoginGuard
	savedInsert := insertAuthAudit
	defer func() {
		authservice.DefaultAdminLoginGuard = savedGuard
		insertAuthAudit = savedInsert
	}()

	guard := authservice.NewAdminLoginGuard(1000)
	authservice.DefaultAdminLoginGuard = guard

	var auditWrites atomic.Int32
	insertAuthAudit = func(_ database.Querier, item *logutils.SysOptLogItem) error {
		if item != nil && strings.Contains(item.Details, "限流锁定") {
			auditWrites.Add(1)
		}
		return nil
	}

	// 先让默认 Fiber 测试来源 IP（0.0.0.0）对目标账号连续失败 5 次进入锁定态
	for range 5 {
		guard.RecordFailure("0.0.0.0", "locked_admin")
	}

	cont := &UserAuthCont{}
	app := fiber.New()
	app.Post("/login", func(ctx fiber.Ctx) error {
		// 使用非 nil 占位 *pgxpool.Pool，因请求在限流拦截阶段即返回，不会实际触库
		pnctx := &pncontext.PnContext{Ctx: ctx, DB: &pgxpool.Pool{}}
		return cont.Page_Login(pnctx)
	})

	payload := []byte(`{"username":"locked_admin","password":"wrong-password"}`)
	for i := range 100 {
		req, err := http.NewRequest(http.MethodPost, "/login", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("第 %d 次请求失败: %v", i+1, err)
		}
		var body pncontext.Resp
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			_ = resp.Body.Close()
			t.Fatalf("第 %d 次响应解析失败: %v", i+1, err)
		}
		_ = resp.Body.Close()
		if body.Code != utils.Resp_code_loginFail10030 {
			t.Fatalf("第 %d 次被拒响应码错误: got=%d want=%d", i+1, body.Code, utils.Resp_code_loginFail10030)
		}
	}

	if got := auditWrites.Load(); got != 1 {
		t.Fatalf("锁定后连续 100 次被拒请求应仅落库 1 条审计记录，实际写入 %d 条", got)
	}
}

// TestOidcTicketCacheAtomicPop 验证 OIDC 一次性票据迁入 core/cache 后的一次性原子消费语义。
func TestOidcTicketCacheAtomicPop(t *testing.T) {
	prev := cache.Default()
	cache.SetDefault(cache.NewMemoryStore(64))
	t.Cleanup(func() { cache.SetDefault(prev) })

	ctx := context.Background()
	if !putOidcTicket(ctx, "tk-once", fiber.Map{"username": "alice"}, 30*time.Second) {
		t.Fatal("写入 OIDC 票据失败")
	}
	got, ok := takeOidcTicket(ctx, "tk-once")
	if !ok || got["username"] != "alice" {
		t.Fatalf("首次消费 OIDC 票据应命中: ok=%v got=%+v", ok, got)
	}
	if _, ok := takeOidcTicket(ctx, "tk-once"); ok {
		t.Fatal("OIDC 票据被消费一次后不得再次命中")
	}
	if _, ok := takeOidcTicket(ctx, ""); ok {
		t.Fatal("空票据不得命中")
	}
}
