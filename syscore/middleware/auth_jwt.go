// Package middleware 登录校验、权限检查、操作日志（IsAuthenticated），以及登录令牌的签发和解析。
package middleware

import (
	"context"
	"errors"
	"path"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/logutils"
	"github.com/pony5551/PnWind/syscore/models"
	"github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/session"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
	"github.com/golang-jwt/jwt/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// TokenLife 登录令牌的有效期（默认 72 小时，可通过配置文件 TokenLifeHours 覆盖）。
// 登录接口回给前端的 expires 与过期令牌清理使用同一个值。
var TokenLife = 72 * time.Hour

const (
	// 免个人按钮权限豁免必须同时匹配完整页面路径后缀与 act，兼顾自定义 LoadRuters 前缀并防止跨模块末段碰撞。
	mainMenuPageSuffix  = "/sysmgr/sysset/sysmenus"
	mainMenuActName     = "getmainmenu"
	sysConfigPageSuffix = "/sysmgr/sysset/sysconfigs"
	sysConfigActName    = "getsysconfig"

	authDBTimeout = 15 * time.Second // 鉴权查库的单步超时
)

// -------------------------------------------------------------------------
// 登录令牌（JWT）
// -------------------------------------------------------------------------

// GenerateJWT 签发登录令牌。tokenid 是令牌的编号，登记在 db_sys_tokenlist 的 token_id 列里；token 是回给前端的令牌本身。
func GenerateJWT(userid string, userroles []string, sRemoteAddr string) (tokenid, token string, err error) {
	tokenid, err = utils.GenerateSnowFlakeId()
	if err != nil {
		log.Println(err)
		return "", "", err
	}
	payload := models.LoginClaims{UserId: userid, UserRoles: userroles, RemoteAddr: sRemoteAddr}
	payload.ID = tokenid
	payload.Issuer = models.JwtIssuer
	payload.ExpiresAt = jwt.NewNumericDate(time.Now().Add(TokenLife)) // 定义过期时间
	token, err = jwt.NewWithClaims(jwt.SigningMethodHS256, payload).SignedString([]byte(models.SecretKey))
	return tokenid, token, err
}

// ParseJWT 验签并取出令牌里的内容：签名要对，算法是签发时用的 HS256。
// 支持双钥零停机轮换：优先用主密钥 models.SecretKey 验签，仅当签名不匹配且配置了 models.PreviousSecretKey 时回退旧密钥验签一次。
// allowExpired 为 false 时还要求是本系统签发的、没有过期；
// 退出登录时传 true：已经过期的令牌也要能把它的在线记录清掉。
func ParseJWT(token string, allowExpired bool) (*models.LoginClaims, error) {
	options := []jwt.ParserOption{jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()})}
	if allowExpired {
		options = append(options, jwt.WithoutClaimsValidation())
	} else {
		options = append(options, jwt.WithExpirationRequired(), jwt.WithIssuer(models.JwtIssuer))
	}
	parseWithKey := func(secret string) (*models.LoginClaims, error) {
		payload := &models.LoginClaims{}
		_, err := jwt.ParseWithClaims(token, payload, func(*jwt.Token) (any, error) {
			return []byte(secret), nil
		}, options...)
		if err != nil {
			return nil, err
		}
		return payload, nil
	}

	payload, err := parseWithKey(models.SecretKey)
	if err == nil {
		return payload, nil
	}
	if errors.Is(err, jwt.ErrTokenSignatureInvalid) &&
		models.PreviousSecretKey != "" &&
		models.PreviousSecretKey != models.SecretKey {
		return parseWithKey(models.PreviousSecretKey)
	}
	return nil, err
}

// TokenFromRequest 从请求头里取登录令牌：先看 Authorization（可以带 Bearer 前缀），再看 Access-Token。
// 不从 Cookie 和地址参数里取：Cookie 浏览器会自动带上，别的网站的页面能借着登录状态发请求；地址会留在各处的日志里。
//
// WebSocket 的握手例外：浏览器建 WebSocket 时加不了请求头，令牌放在子协议里（new WebSocket(地址, [令牌])），
// 也就是 Sec-WebSocket-Protocol 头。它同样要由页面的脚本主动给出，浏览器不会自动带上。
func TokenFromRequest(ctx fiber.Ctx) string {
	if token := strings.TrimPrefix(ctx.Get(fiber.HeaderAuthorization), "Bearer "); token != "" {
		return token
	}
	if token := ctx.Get("Access-Token"); token != "" {
		return token
	}
	if strings.EqualFold(ctx.Get(fiber.HeaderUpgrade), "websocket") {
		return ctx.Get(fiber.HeaderSecWebSocketProtocol)
	}
	return ""
}

// PurgeExpiredTokens 清理 db_sys_tokenlist 中已超过 TokenLife 的过期令牌行（配合 idx_sys_tokenlist_created_at 走索引扫描）。
// 由定时任务周期触发，避免每次登录同步执行全表 DELETE 引发锁竞争。
func PurgeExpiredTokens(ctx context.Context, db *pgxpool.Pool) (int64, error) {
	if db == nil {
		return 0, nil
	}
	qCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	tag, err := db.Exec(qCtx, "DELETE FROM db_sys_tokenlist WHERE created_at < $1", time.Now().Add(-TokenLife))
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// -------------------------------------------------------------------------
// IsAuthenticated 登录校验与权限检查
//
// 由 SysRouter 挂在每一组路由的每个页面上，见 main.go 里的 SysRouter.Auth。
// 注册成"不用登录"的页面（routers.RegisterPublicController，例如登录页）不经过这里。
//
// 一个请求依次过这几关：
//
//	1. 令牌：签名对、没有过期            不对：HTTP 401，令牌无效（-10010）
//	2. 令牌还登记在令牌表里              已经退出或被踢下线：HTTP 401，未找到令牌（-10009）
//	                                     同时按节流策略刷新最近活动时间和地址
//	3. 这个操作在菜单表里登记了按钮行    没有登记：未配置权限（-30001）。取主菜单、取系统参数（完整路径匹配）登录即可调
//	4. 按钮行上要求记操作日志的          等请求处理完写一条带结果标记（[成功]/[无权]/[失败]）的脱敏操作日志
//	5. 个人权限：按钮行的菜单分组和登录的人对得上（管理菜单要管理员，用户菜单要用户），
//	   而且令牌的菜单权限里有它          不然：没有权限（-30002）。超级管理员只免后一半，分组照样要对上
//
// 权限键是 m_<页面名>:<act>，例如 m_sysdept:add，和菜单表里按钮行的 name 一致。
// -------------------------------------------------------------------------

// NewAuth 构造绑定到指定应用容器 app 的登录校验与权限中间件（支持多实例隔离，避免热路径读取全局 core.GConfig）。
func NewAuth(app *core.App) fiber.Handler {
	return func(ctx fiber.Ctx) error {
		return authenticateRequest(ctx, app)
	}
}

// IsAuthenticated 兼容入口：使用全局默认应用容器 core.GConfig 执行登录校验与权限检查。
func IsAuthenticated(ctx fiber.Ctx) error {
	return authenticateRequest(ctx, core.GConfig)
}

func authenticateRequest(ctx fiber.Ctx, app *core.App) (retErr error) {
	if app == nil {
		app = core.GConfig
	}
	// 路由登记的地址是 <页面地址>/:act?（见 SysRouter.Setup），例如 /web/sysmgr/sysset/sysdept/:act?：
	// 去掉最后一段是页面地址，act 是请求地址里的最后一段
	pagePath := strings.ToLower(path.Dir(ctx.Route().Path))
	act := strings.Clone(ctx.Params("act"))
	pageMeta := routers.PageFromCtx(ctx)
	pageAct := "m_" + path.Base(pagePath) + ":" + act
	if pageMeta != nil {
		pageAct = pageMeta.PermKey(act)
	}

	// 1. 令牌验签
	payload, err := ParseJWT(TokenFromRequest(ctx), false)
	if err != nil {
		return respUnauthorized(ctx, utils.Resp_code_loginFail10010)
	}

	// 2. 会话核验：优先命中 SessionStore L1 分片内存缓存（~200ns 零 DB RTT），未命中时单飞回源；
	//    活跃时间（updated_at/ip）转由异步去重缓冲批量 UNNEST 刷盘，消除高并发同行写锁竞争。
	db := app.MainPool()
	if db == nil {
		return errors.New("主数据库连接[db1]未连接或已释放")
	}
	dbCtx, cancel := context.WithTimeout(ctx.Context(), authDBTimeout)
	defer cancel()

	ip := strings.Clone(ctx.IP()) // 只记地址，不带端口；令牌表和操作日志记的都是它
	principal, err := session.Default().Lookup(dbCtx, db, payload.ID)
	if database.IsNoRows(err) {
		return respUnauthorized(ctx, utils.Resp_code_loginFail10009)
	}
	if err != nil {
		return err
	}
	session.Default().RecordTouch(db, principal, ip, time.Now())
	pncontext.SetToken(ctx, principal) // 存入页面对象：页面里的 pnctx.TokenList（含 O(1) PermMap 与管理员 DeptID）

	// 3. 按钮行：优先检查页面注册时声明的 LoginOnly 白名单；未走 SysRouter 注入元数据时保留官方主菜单与系统参数后缀兜底；
	// 其余操作优先命中进程内无锁只读缓存（TTL 30s + 菜单变更主动失效），消除每请求自连接查库。
	if (pageMeta != nil && pageMeta.IsLoginOnly(act)) ||
		(strings.HasSuffix(pagePath, mainMenuPageSuffix) && act == mainMenuActName) ||
		(strings.HasSuffix(pagePath, sysConfigPageSuffix) && act == sysConfigActName) {
		return ctx.Next()
	}
	menuAuth, found, err := lookupMenuAuth(dbCtx, db, pageAct)
	if err != nil {
		return err
	}
	if !found {
		return pncontext.NewError(utils.Resp_code_authFail30001, utils.RespCodeEnum(utils.Resp_code_authFail30001).CodeParse())
	}
	title := menuAuth.MenuTitle.String + "-" + menuAuth.Title.String // 例如 部门管理-添加

	// 4. 操作日志：等这个请求处理完再写，被第 5 步拒绝的请求也记；
	// 通过 completed 标志识别下游 panic，并结合 retErr 与 pncontext.RespCode(ctx) 准确区分 [成功]/[无权]/[失败]；
	// 常规操作日志优先投递至有界异步批量队列（未启动或停机收尾期间自动回退同步写库），降低热路径 P99 延迟。
	completed := false
	if menuAuth.Loged {
		logItem := logutils.SysOptLogItem{
			UserType:  principal.Token.UserType,
			UserId:    principal.Token.UserId,
			Type:      "用户操作",
			Events:    act,
			Details:   title,
			PagePath:  pagePath,
			PageQuery: logutils.Query(string(ctx.Request().URI().QueryString())),
			PageForm:  logutils.Body(ctx.BodyRaw()), // 请求体的原样（脱敏后），和页面里 pnctx.Bind 读的是同一份；不管 Content-Type 是什么都记
			Ip:        ip,
		}
		defer func() {
			logItem.Details = title + auditOutcomeTag(completed, retErr, ctx)
			logutils.EnqueueLogOpt(db, &logItem)
		}()
	}

	// 5. 个人权限。先看菜单分组：这一行是管理菜单的，登录的得是管理员；是用户菜单的，得是用户（令牌表的 user_type）。
	//    对不上的一律拒绝，令牌的菜单权限里有这个操作也不行，超级管理员也不例外：两种人各用各的接口，谁也调不了另一组的。
	//    分组对上以后：超级管理员不查；其他人的 O(1) PermMap 里要有这个操作，精确匹配
	if menuAuth.MenuClass != principal.MenuClass() ||
		(!principal.IsSuperAdmin() && !principal.HasPerm(pageAct)) {
		completed = true
		return pncontext.NewError(utils.Resp_code_authFail30002, "您没有【"+title+"】的操作权限")
	}
	retErr = ctx.Next()
	completed = true
	return retErr
}

// auditOutcomeTag 根据执行是否正常返回、返回错误以及 RespOK/RespErr 记录的业务码生成审计后缀标签。
func auditOutcomeTag(completed bool, err error, ctx fiber.Ctx) string {
	if !completed {
		return "[失败]"
	}
	if err != nil {
		var bizErr *pncontext.Error
		if errors.As(err, &bizErr) && bizErr.Code == utils.Resp_code_authFail30002 {
			return "[无权]"
		}
		return "[失败]"
	}
	if code, ok := pncontext.RespCode(ctx); ok && code != 0 {
		if code == utils.Resp_code_authFail30002 {
			return "[无权]"
		}
		return "[失败]"
	}
	return "[成功]"
}

// respUnauthorized 令牌有问题时的响应：HTTP 状态码 401，响应体仍然是 {code, message, data}。
func respUnauthorized(ctx fiber.Ctx, code int) error {
	return ctx.Status(fiber.StatusUnauthorized).JSON(pncontext.Resp{Code: code, Message: utils.RespCodeEnum(code).CodeParse()})
}
