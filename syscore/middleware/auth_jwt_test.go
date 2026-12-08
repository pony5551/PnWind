package middleware

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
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
