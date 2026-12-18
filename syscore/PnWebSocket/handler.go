// 文件职责（handler.go）：WebSocket 握手 Origin 防 CSWSH 校验、JWT + SessionStore 管理员鉴权中间件与 Fiber /ws 路由挂载。
package PnWebSocket

import (
	"context"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/models"
	"github.com/pony5551/PnWind/syscore/session"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/contrib/v3/websocket"
	"github.com/gofiber/fiber/v3"
)

// isLoopbackHostPort 判断 host 或 host:port 的主机部分是否为本机环回地址（localhost / 127.0.0.0/8 / ::1）。
func isLoopbackHostPort(hostport string) bool {
	h := strings.TrimSpace(hostport)
	if h == "" {
		return false
	}
	if parsedHost, _, err := net.SplitHostPort(h); err == nil {
		h = parsedHost
	} else {
		h = strings.Trim(h, "[]")
	}
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// checkWSOrigin 校验浏览器 WebSocket 握手的 Origin 头，防止跨站 WebSocket 劫持（CSWSH）：
//   - 无 Origin 头（原生/命令行客户端）放行；
//   - 同源请求（Origin 的 host 与请求 Host 一致，忽略大小写）始终放行；
//   - Origin 与 Host 同为本机环回地址时放行（兼容本地前端开发代理如 localhost:8848 -> 127.0.0.1:9001，同时仍拦截外站跨源请求本机服务）；
//   - 其余跨源请求仅在精确命中 AllowedOrigins 白名单时放行（不接受 "*" 通配）。
func (c *PnChatCenter) checkWSOrigin(ctx fiber.Ctx) bool {
	origin := strings.TrimSpace(ctx.Get("Origin"))
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	reqHost := ctx.Host()
	if strings.EqualFold(u.Host, reqHost) {
		return true
	}
	if isLoopbackHostPort(u.Host) && isLoopbackHostPort(reqHost) {
		return true
	}
	for _, allowed := range c.AllowedOrigins {
		if allowed != "*" && strings.EqualFold(strings.TrimSpace(allowed), origin) {
			return true
		}
	}
	return false
}

// UseWebSocket 兼容入口：绑定到全局 core.GConfig 并挂载 GET /ws 鉴权中间件与升级路由。
func (c *PnChatCenter) UseWebSocket(app *fiber.App) {
	c.UseWebSocketForApp(core.GConfig, app)
}

// UseWebSocketForApp 精确挂载 GET /ws 鉴权中间件与升级路由，绑定至指定 core.App（去全局单例耦合），
// 并将 Hub 注册进 app.Tasks 与 syscore/hooks 多播会话吊销事件（取代旧单槽位 SetKickUsersHook）。
func (c *PnChatCenter) UseWebSocketForApp(coreApp *core.App, app *fiber.App) {
	if coreApp == nil {
		coreApp = core.GConfig
	}
	globalCenter.Store(c)
	hooks.Default.OnSessionRevoked(func(ev hooks.SessionRevokedEvent) {
		for _, uid := range ev.UserIDs {
			c.KickByUserID(uid)
		}
	})

	wsAuth := func(ctx fiber.Ctx) error {
		if !c.checkWSOrigin(ctx) {
			log.Warnf("websocket 拒绝非允许来源 Origin=%q Host=%q ip=%s", ctx.Get("Origin"), ctx.Host(), ctx.IP())
			return ctx.Status(fiber.StatusForbidden).JSON(fiber.Map{
				"code":    utils.Resp_code_authFail30002,
				"message": "非法的 WebSocket 来源",
			})
		}

		// 优先支持标准 Authorization: Bearer / Access-Token，同时兼容浏览器子协议 Sec-Websocket-Protocol。
		// 注意：middleware.TokenFromRequest 在 WebSocket 升级请求下也会读取 Sec-Websocket-Protocol，
		// 因此需显式判断请求头是否自带 Authorization / Access-Token，以准确决定握手响应是否回显子协议名（RFC 6455）。
		subProtoToken := strings.Clone(ctx.Get(SecWebsocketProtocol))
		hasHeaderToken := strings.TrimPrefix(ctx.Get(fiber.HeaderAuthorization), "Bearer ") != "" || ctx.Get("Access-Token") != ""
		accessToken := middleware.TokenFromRequest(ctx)
		usedSubProto := !hasHeaderToken && subProtoToken != ""
		if accessToken == "" && subProtoToken != "" {
			accessToken = subProtoToken
			usedSubProto = true
		}

		payload, err := middleware.ParseJWT(accessToken, false)
		if err != nil {
			pageResp := fiber.Map{
				"code":    utils.Resp_code_loginFail10010,
				"message": utils.RespCodeEnum(utils.Resp_code_loginFail10010).CodeParse(),
			}
			return ctx.Status(fiber.StatusUnauthorized).JSON(pageResp)
		}

		// 统一走 SessionStore 核验令牌与异步合并活跃时间刷新，消除手写 SELECT * 与同步 UPDATE
		db := coreApp.MainPool()
		if db == nil {
			return fiber.ErrServiceUnavailable
		}
		dbCtx, cancel := context.WithTimeout(ctx.Context(), wsDBTimeout)
		defer cancel()

		principal, err := session.Default().Lookup(dbCtx, db, payload.ID)
		if err != nil {
			if !database.IsNoRows(err) {
				log.Warnf("websocket 查询令牌失败 token_id=%s: %v", payload.ID, err)
			}
			pageResp := fiber.Map{
				"code":    utils.Resp_code_loginFail10009,
				"message": utils.RespCodeEnum(utils.Resp_code_loginFail10009).CodeParse(),
			}
			return ctx.Status(fiber.StatusUnauthorized).JSON(pageResp)
		}
		// 管理员通道（/ws）仅限管理员（user_type=1）接入，普通用户（user_type=2）一律拒绝
		if principal.Token.UserType != models.UserTypeAdmin {
			pageResp := fiber.Map{
				"code":    utils.Resp_code_authFail30002,
				"message": utils.RespCodeEnum(utils.Resp_code_authFail30002).CodeParse(),
			}
			return ctx.Status(fiber.StatusForbidden).JSON(pageResp)
		}

		// 记录活跃时间（异步合并刷盘），并深拷贝 Ip 避免悬垂引用 fasthttp 缓冲
		now := time.Now()
		ip := strings.Clone(ctx.IP())
		session.Default().RecordTouch(db, principal, ip, now)
		tokenList := principal.Token
		tokenList.UpdatedAt = now
		tokenList.Ip = ip
		// ws 不需要页面权限判断
		tokenList.UserMenuSet = []string{}

		if websocket.IsWebSocketUpgrade(ctx) {
			// 仅当客户端经由 Sec-Websocket-Protocol 传递时才按 RFC 6455 回显协议名；Bearer 方式不向响应头回显令牌
			if usedSubProto {
				ctx.Response().Header.Set(SecWebsocketProtocol, subProtoToken)
			}
			ctx.Locals("allowed", true)
			ctx.Locals("tokenList", tokenList)
			return ctx.Next()
		}

		return ctx.SendStatus(fiber.StatusUpgradeRequired)
	}

	if err := c.Start(coreApp.Tasks); err != nil {
		log.Errorf("启动 WebSocket Hub 失败: %v", err)
	}

	app.Get("/ws", wsAuth, websocket.New(func(con *websocket.Conn) {
		c.serveConn(con)
	}))
}
