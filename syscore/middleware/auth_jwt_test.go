package middleware

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/pnlibs"
	authmodels "github.com/pony5551/PnWind/syscore/models"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TestTokenLifeDefault72Hours 验证默认令牌有效期保持 72 小时兼容既有前端。
func TestTokenLifeDefault72Hours(t *testing.T) {
	if TokenLife != 72*time.Hour {
		t.Fatalf("默认 TokenLife 应为 72h，实际为 %v", TokenLife)
	}
}

// TestAuditOutcomeTagAccuracy 验证操作日志结果标记准确区分成功、RespErr 拒权/业务失败、返回业务错误与下游 panic。
func TestAuditOutcomeTagAccuracy(t *testing.T) {
	cases := []struct {
		name      string
		completed bool
		retErr    error
		respCode  *int
		want      string
	}{
		{name: "normal_ok", completed: true, retErr: nil, respCode: intPtr(0), want: "[成功]"},
		{name: "resperr_forbidden", completed: true, retErr: nil, respCode: intPtr(utils.Resp_code_authFail30002), want: "[无权]"},
		{name: "resperr_delete_disabled", completed: true, retErr: nil, respCode: intPtr(utils.Resp_code_OptFail90001), want: "[失败]"},
		{name: "err_forbidden", completed: true, retErr: pncontext.NewError(utils.Resp_code_authFail30002, "无权"), want: "[无权]"},
		{name: "err_internal", completed: true, retErr: errors.New("db err"), want: "[失败]"},
		{name: "handler_panic", completed: false, retErr: nil, want: "[失败]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := fiber.New()
			var got string
			app.Get("/t", func(ctx fiber.Ctx) error {
				pn := &pncontext.PnContext{Ctx: ctx}
				if tc.respCode != nil {
					if *tc.respCode == 0 {
						_ = pn.RespOK(nil, "")
					} else {
						_ = pn.RespErr(*tc.respCode, "denied")
					}
				}
				got = auditOutcomeTag(tc.completed, tc.retErr, ctx)
				return nil
			})
			req, _ := http.NewRequest(http.MethodGet, "/t", nil)
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("测试请求失败: %v", err)
			}
			_ = resp.Body.Close()
			if got != tc.want {
				t.Fatalf("auditOutcomeTag = %q，期望 %q", got, tc.want)
			}
		})
	}
}

func intPtr(v int) *int { return &v }

// TestTokenFromRequestWebSocketSubProtocol 验证 TokenFromRequest 的取令牌优先级及 WebSocket 握手子协议例外：
// 仅在 Upgrade: websocket 握手请求下才从 Sec-WebSocket-Protocol 提取令牌，普通 HTTP 请求不读取该头。
func TestTokenFromRequestWebSocketSubProtocol(t *testing.T) {
	app := fiber.New()
	var got string
	app.Get("/t", func(ctx fiber.Ctx) error {
		got = TokenFromRequest(ctx)
		return ctx.SendStatus(fiber.StatusOK)
	})

	cases := []struct {
		name    string
		headers map[string]string
		want    string
	}{
		{
			name:    "bearer_priority",
			headers: map[string]string{"Authorization": "Bearer tok-auth", "Access-Token": "tok-at", "Upgrade": "websocket", "Sec-WebSocket-Protocol": "tok-ws"},
			want:    "tok-auth",
		},
		{
			name:    "access_token_priority",
			headers: map[string]string{"Access-Token": "tok-at", "Upgrade": "websocket", "Sec-WebSocket-Protocol": "tok-ws"},
			want:    "tok-at",
		},
		{
			name:    "ws_subprotocol_allowed",
			headers: map[string]string{"Upgrade": "websocket", "Sec-WebSocket-Protocol": "tok-ws"},
			want:    "tok-ws",
		},
		{
			name:    "non_ws_ignores_subprotocol",
			headers: map[string]string{"Sec-WebSocket-Protocol": "tok-ws"},
			want:    "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got = ""
			req, _ := http.NewRequest(http.MethodGet, "/t", nil)
			for k, v := range tc.headers {
				req.Header.Set(k, v)
			}
			resp, err := app.Test(req)
			if err != nil {
				t.Fatalf("测试请求失败: %v", err)
			}
			_ = resp.Body.Close()
			if got != tc.want {
				t.Fatalf("TokenFromRequest = %q，期望 %q", got, tc.want)
			}
		})
	}
}

// TestMenuAuthCacheHitAndInvalidation 验证 REQ-05 验收条件：
// 按钮权限元数据缓存命中单飞去重（100 并发仅查库 1 次）、菜单修改主动失效立即生效、TTL 到期刷新及不同 DB 实例隔离。
func TestMenuAuthCacheHitAndInvalidation(t *testing.T) {
	savedLoader := menuAuthLoader
	savedNow := menuAuthNowFn
	defer func() {
		menuAuthLoader = savedLoader
		menuAuthNowFn = savedNow
		InvalidateMenuAuthCache()
	}()
	InvalidateMenuAuthCache()

	now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	menuAuthNowFn = func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	var dbCalls atomic.Int32
	var logedFlag atomic.Bool
	menuAuthLoader = func(_ context.Context, _ database.Querier) (map[string]authmodels.SysMenuAuth, error) {
		dbCalls.Add(1)
		time.Sleep(10 * time.Millisecond) // 放大并发竞争窗口验证单飞加载
		return map[string]authmodels.SysMenuAuth{
			"m_sysdept:add": {
				Id:        10,
				MenuClass: 0,
				Title:     sql.NullString{String: "添加", Valid: true},
				PageAct:   sql.NullString{String: "m_sysdept:add", Valid: true},
				MenuTitle: sql.NullString{String: "部门管理", Valid: true},
				Loged:     logedFlag.Load(),
			},
		}, nil
	}

	db1 := &pgxpool.Pool{}
	db2 := &pgxpool.Pool{}

	// 1. 100 路并发读取命中单飞缓存，仅查库 1 次
	var wg sync.WaitGroup
	for range 100 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			item, ok, err := lookupMenuAuth(context.Background(), db1, "m_sysdept:add")
			if err != nil || !ok || item.Id != 10 {
				t.Errorf("缓存查询失败: item=%+v ok=%v err=%v", item, ok, err)
			}
		}()
	}
	wg.Wait()
	if got := dbCalls.Load(); got != 1 {
		t.Fatalf("100 路并发查询应单飞仅回源 1 次，实际 %d 次", got)
	}

	// 2. 不存在的按钮也命中负缓存，不回源
	if _, ok, err := lookupMenuAuth(context.Background(), db1, "m_unknown:act"); err != nil || ok {
		t.Fatalf("不存在的按钮应返回 ok=false，实际 ok=%v err=%v", ok, err)
	}
	if got := dbCalls.Load(); got != 1 {
		t.Fatalf("未配置按钮查询不应穿透查库，实际回源 %d 次", got)
	}

	// 3. 菜单修改后主动失效，立即加载到最新的 Loged=true
	logedFlag.Store(true)
	InvalidateMenuAuthCache()
	item, ok, err := lookupMenuAuth(context.Background(), db1, "m_sysdept:add")
	if err != nil || !ok || !item.Loged {
		t.Fatalf("主动失效后未读取到最新菜单配置: item=%+v ok=%v err=%v", item, ok, err)
	}
	if got := dbCalls.Load(); got != 2 {
		t.Fatalf("主动失效后应回源 1 次（累计 2 次），实际 %d 次", got)
	}

	// 4. 超过 TTL（30s）自动刷新
	nowMu.Lock()
	now = now.Add(menuAuthCacheTTL + time.Second)
	nowMu.Unlock()
	if _, ok, err := lookupMenuAuth(context.Background(), db1, "m_sysdept:add"); err != nil || !ok {
		t.Fatalf("TTL 到期刷新失败: ok=%v err=%v", ok, err)
	}
	if got := dbCalls.Load(); got != 3 {
		t.Fatalf("TTL 到期后应回源 1 次（累计 3 次），实际 %d 次", got)
	}

	// 5. 切换不同 *pgxpool.Pool 实例不串用缓存
	if _, ok, err := lookupMenuAuth(context.Background(), db2, "m_sysdept:add"); err != nil || !ok {
		t.Fatalf("新 DB 实例查询失败: ok=%v err=%v", ok, err)
	}
	if got := dbCalls.Load(); got != 4 {
		t.Fatalf("不同 DB 实例应独立回源（累计 4 次），实际 %d 次", got)
	}
}

// TestParseJWTDualKeyRotation 验证双钥零停机轮换：旧密钥签发的令牌在切换主密钥并保留 PreviousSecretKey 期间可无感验签，
// 新签发恒使用新主密钥，移除旧密钥后旧令牌立即失效。
func TestParseJWTDualKeyRotation(t *testing.T) {
	oldMain := authmodels.SecretKey
	oldPrev := authmodels.PreviousSecretKey
	oldGen := core.GConfig.IdGen
	if core.GConfig.IdGen == nil {
		gen, err := pnlibs.NewPnIDGenerator(pnlibs.DefaultConfig())
		if err != nil {
			t.Fatalf("初始化雪花 ID 生成器失败: %v", err)
		}
		core.GConfig.IdGen = gen
		t.Cleanup(func() {
			gen.Stop()
			core.GConfig.IdGen = oldGen
		})
	}
	t.Cleanup(func() {
		authmodels.SecretKey = oldMain
		authmodels.PreviousSecretKey = oldPrev
	})

	keyV1 := "old-jwt-secret-key-at-least-32-bytes-0001"
	keyV2 := "new-jwt-secret-key-at-least-32-bytes-0002"

	// 1. v1 阶段签发旧令牌
	authmodels.SecretKey = keyV1
	authmodels.PreviousSecretKey = ""
	_, tokV1, err := GenerateJWT("u1", []string{"r_Admin"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("v1 签发 JWT 失败: %v", err)
	}

	// 2. 切换至 v2 主密钥并配置 v1 为 PreviousSecretKey：新旧令牌均可验签，新签发用 v2
	authmodels.SecretKey = keyV2
	authmodels.PreviousSecretKey = keyV1
	if claims, err := ParseJWT(tokV1, false); err != nil || claims.UserId != "u1" {
		t.Fatalf("轮换过渡期旧密钥令牌应验签通过: claims=%+v err=%v", claims, err)
	}
	_, tokV2, err := GenerateJWT("u2", []string{"r_Admin"}, "127.0.0.1")
	if err != nil {
		t.Fatalf("v2 签发 JWT 失败: %v", err)
	}
	if claims, err := ParseJWT(tokV2, false); err != nil || claims.UserId != "u2" {
		t.Fatalf("轮换过渡期新密钥令牌应验签通过: claims=%+v err=%v", claims, err)
	}

	// 3. 过渡期结束撤掉 PreviousSecretKey：仅 v2 令牌有效，v1 令牌拒签
	authmodels.PreviousSecretKey = ""
	if _, err := ParseJWT(tokV1, false); err == nil {
		t.Fatal("移除旧密钥后，v1 令牌应当验签失败")
	}
	if claims, err := ParseJWT(tokV2, false); err != nil || claims.UserId != "u2" {
		t.Fatalf("移除旧密钥后，v2 令牌仍应验签通过: claims=%+v err=%v", claims, err)
	}
}
