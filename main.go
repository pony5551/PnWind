package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // 把时区数据编进程序：精简的容器镜像里没有时区文件，不带的话设了环境变量 TZ 也还是 UTC（clickhouse 的驱动也带了它，这里明写一遍，不靠别人）

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pnpartmgr"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/core/router"
	authmodels "github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/PnWebSocket"
	sys_middleware "github.com/pony5551/PnWind/syscore/middleware"
	sys_routers "github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"

	// 页面所在的包：它们的 init() 里注册页面
	_ "github.com/pony5551/PnWind/sysauth"
	_ "github.com/pony5551/PnWind/sysmgr"
	_ "github.com/pony5551/PnWind/sysuser"

	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/compress"
	"github.com/gofiber/fiber/v3/middleware/limiter"
	"github.com/gofiber/fiber/v3/middleware/static"
)

func main() {
	// 启动失败的出口：下面各处失败时把错误赋给 err 再 return，由这个 defer 给退出码。
	// 它要一直是 main 的第一句：排在它前面的 defer 会被 os.Exit 跳过。
	// 下面的 if 里要写 err = …：写成 err := … 是新建一个 err，这里看到的还是 nil，退出码就成了 0
	var err error
	defer func() {
		if err != nil {
			// 退出码 1：systemd、docker 这些靠退出码判断服务有没有起来、要不要重启
			os.Exit(1)
		}
	}()
	// -------------------------------------------------------------------------
	// 配置文件加载
	// -------------------------------------------------------------------------

	if err = core.GConfig.LoadConfig("./conf/dbconfig.json"); err != nil {
		log.Errorln(err)
		return
	}
	config := core.GConfig.Conf

	// -------------------------------------------------------------------------
	// 全局配置赋值
	// -------------------------------------------------------------------------

	core.GConfig.DeviceId = config.GetInt64("DeviceId")                   // 节点号：用来生成雪花 ID，也记进操作日志
	core.GConfig.ServerAddr = config.GetString("ServerAddr")              // 监听地址，例如 :9001
	core.GConfig.ProxyProtocol = config.GetBool("ProxyProtocol")          // PROXY 协议的开关：服务前面有负载均衡时打开，用它取得真实的客户端地址
	core.GConfig.ProxyTrusted = config.GetStringSlice("ProxyTrusted")     // 可信代理的 IP 或网段，只采用它们发来的 PROXY 头
	core.GConfig.TrustProxyHeader = config.GetString("TrustProxyHeader")  // L7 HTTP 反向代理真实 IP 头（如 X-Forwarded-For），开启时需同时配置 TrustedProxies
	core.GConfig.TrustedProxies = config.GetStringSlice("TrustedProxies") // L7 反向代理可信 IP 或网段清单
	core.GConfig.PprofAddr = config.GetString("PprofAddr")                // 性能剖析（pprof）：配置了才开（例如 127.0.0.1:6060），单独一个端口，只能是本机地址
	core.GConfig.SysApiEnabled = config.GetBool("SysApiEnabled")
	core.GConfig.OpenDataDelete = config.GetBool("OpenDataDelete") // 是否开放删除数据
	core.GConfig.Debug = config.GetBool("Debug")                   // 调试模式（默认 false）：仅开发期开启，启用模板热重载与调试入口
	core.GConfig.Fiber.ErrorHandler = utils.ErrorHandler           // 统一的错误出口
	if hours := config.GetInt("TokenLifeHours"); hours > 0 {
		sys_middleware.TokenLife = time.Duration(hours) * time.Hour
	}
	// 可选的 HTTP 连接与请求体限额：配置文件不写时沿用 core.NewSysConfig() 的安全默认值
	if mb := config.GetInt("BodyLimitMB"); mb > 0 {
		core.GConfig.Fiber.BodyLimit = mb * 1024 * 1024
	}
	if sec := config.GetInt("ReadTimeoutSec"); sec > 0 {
		core.GConfig.Fiber.ReadTimeout = time.Duration(sec) * time.Second
	}
	if sec := config.GetInt("WriteTimeoutSec"); sec > 0 {
		core.GConfig.Fiber.WriteTimeout = time.Duration(sec) * time.Second
	}
	if sec := config.GetInt("IdleTimeoutSec"); sec > 0 {
		core.GConfig.Fiber.IdleTimeout = time.Duration(sec) * time.Second
	}

	// 日志文件放在哪：不写是可执行文件所在目录下的 logs。目录没有就建；建不出来、没有权限写就不启动
	if err = log.SetDir(config.GetString("LogDir")); err != nil {
		log.Errorln(err)
		return
	}
	// 日志只写文件、不写控制台：标准输出交给 systemd、docker 收集的时候打开，不然同一条日志存两份；不写是两路都写
	log.SetFileOnly(config.GetBool("LogFileOnly"))
	// 日志保留天数：过期的日期目录现在清理一次，之后每换一天清理一次；不写按 365 天
	log.SetKeepDays(config.GetInt("LogKeepDays"))
	// 日志里的时间、日期目录哪一刻换、定时任务的 cron 都按进程的时区。记一行：容器里忘了设环境变量 TZ 的话，这里看得出是 UTC
	log.Println("时区:", time.Now().Format("MST -07:00"))

	if core.GConfig.ProxyProtocol {
		// 本机环回地址也算可信代理（精确 IPv4 127.0.0.1/32 和 IPv6 ::1，不放宽整个 127.0.0.0/8）
		core.GConfig.ProxyTrusted = append(core.GConfig.ProxyTrusted, "127.0.0.1/32", "::1")
	}

	// 登录令牌的签名密钥：不写在代码里，没有配置或者太短就不启动
	authmodels.SecretKey = config.GetString("JwtSecret")
	if len(authmodels.SecretKey) < 32 {
		err = errors.New("配置文件里的 JwtSecret（登录令牌的签名密钥）没有配置，或者不足 32 个字符")
		log.Errorln(err)
		return
	}

	// -------------------------------------------------------------------------
	// 数据库初始化
	// -------------------------------------------------------------------------

	// 按配置文件里的 dbs 连接各个数据库：有一个写错了或者连不上，就不启动
	if err = core.GConfig.InitDbPool(); err != nil {
		log.Errorln("连接数据库出错:", err)
		return
	}
	// 取主库（db1），配置里没有它就不启动
	DBOne, err := core.GConfig.GetMainDB() // 和上面的 var err 在同一层，这个 := 用的就是它，不是新建
	if err != nil {
		log.Errorln("初始化DBOne错误:", err.Error())
		return
	}

	// -------------------------------------------------------------------------
	// 系统初始化
	// -------------------------------------------------------------------------

	// 从主库的 db_sys_config 表加载系统设置
	err = utils.LoadSysConfig(DBOne, core.GConfig.SysConfigCache)
	if err != nil {
		log.Errorln(err.Error())
		return
	}

	// 启动安全巡检：若超级管理员仍使用初始种子口令，输出醒目告警提示尽快改密
	var superPwd string
	if qErr := DBOne.Get(&superPwd, "SELECT password FROM db_sys_admin WHERE user_id = 'superadmin' LIMIT 1"); qErr == nil && utils.IsDefaultSeedPassword(superPwd) {
		log.Warnln("安全警告：超级管理员 superadmin 仍在使用初始默认密码，请尽快登录后修改密码！")
	}

	// -------------------------------------------------------------------------
	// 分区表
	// -------------------------------------------------------------------------

	// 按月分区的表，后面几个月的分区要提前建出来，过期分区自动清理（默认保留 6 个月，可通过 SetKeepMonths / SetTableKeepMonths 调整或设为 0 关闭）：
	// 启动时检查一次，之后每天 3 点再检查一次。
	// 现在只有演示用的 db_demo_partition（建表语句在 sql/0001_create_tables.sql）；业务上按月分区的表，往这个列表里加表名
	partTables := []string{"db_demo_partition"}
	pm := pnpartmgr.NewPnPartitionManager(DBOne)
	// 过去 1 个月到未来 3 个月。这一次出错只记日志（分区管理器自己记了）、照常启动：分区是提前建的，每天还会再检查
	_ = pm.CheckPartitionsAll(partTables, 3, 1)
	// 每天那一次登记成定时任务：进程退出时等它做完，每一轮的结果任务管理器里有（GetAllTasks）
	if err = core.GConfig.Tasks.AddTask(pntask.NewTask("检查分区", "0 0 3 * * *", func(ctx context.Context) error {
		return pm.CheckPartitionsAll(partTables, 3, 1)
	})); err != nil {
		log.Errorln("登记检查分区的定时任务出错:", err)
		return
	}

	// -------------------------------------------------------------------------
	// 服务
	// -------------------------------------------------------------------------

	// 服务插件：在 syscore/service/ 下各自成包，按列表顺序建好、启动（见 core/CORE.md "服务插件"）。
	// authservice 默认不启用 LDAP/OIDC，仅登记每日清理过期受信浏览器的定时任务；配置 Ldap/Oidc 后按需启用外部登录。
	core.GConfig.Services = append(core.GConfig.Services,
		authservice.Plugin{}, // 登录增强（LDAP/OIDC、受信浏览器过期清理）
	)

	// -------------------------------------------------------------------------
	// HTTP 中间件配置（PreSetup）
	// 注意：此处注册的中间件和路由在业务路由之前生效
	// 执行顺序：内核的健康检查和基础中间件 → PreSetup → 业务路由(web/api) → Setup
	// -------------------------------------------------------------------------

	core.GConfig.PreSetup = func(app *fiber.App) {
		// 健康检查、安全响应头、请求编号、访问日志、panic 兜底由内核在这之前挂好了（见 core/middleware.go）

		// 压缩
		app.Use(compress.New())

		// 可选的全局单 IP 限流：不配置或 <= 0 时不限制（避免误拦高并发对外 API）；
		// 需要开启时配置正整数 RateLimitPerMin（每分钟每 IP 最大请求数），自动跳过静态资源，
		// 键使用经过 ProxyProtocol / TrustProxyHeader 加固后的可信 ctx.IP()。
		if rateLimit := config.GetInt("RateLimitPerMin"); rateLimit > 0 {
			app.Use(limiter.New(limiter.Config{
				Max:        rateLimit,
				Expiration: time.Minute,
				KeyGenerator: func(ctx fiber.Ctx) string {
					return ctx.IP()
				},
				Next: func(ctx fiber.Ctx) bool {
					return isRateLimitSkippedPath(ctx.Path())
				},
				LimitReached: func(ctx fiber.Ctx) error {
					return ctx.Status(fiber.StatusTooManyRequests).JSON(fiber.Map{
						"code":    utils.Resp_code_OptFail90002,
						"message": "请求过于频繁，请稍后再试",
						"data":    nil,
					})
				},
			}))
		}

		// 首页（/、/index.html 与管理前端 /mgr、/mgr/、/mgr/index.html）不让浏览器缓存；
		// 仅对精确后缀 .js / .mjs / .css / .html / .htm（且不在 /uploads/ 下）设置带 charset=utf-8 的 Content-Type，
		// 避免宽松子串匹配误改 .json 或上传附件的 MIME 类型导致 XSS。
		app.Use(func(ctx fiber.Ctx) error {
			p := ctx.Path()
			if p == "/" || p == "/index.html" || p == "/mgr" || p == "/mgr/" || p == "/mgr/index.html" {
				ctx.Response().Header.Add("Cache-Control", "no-cache")
				ctx.Response().Header.Add("Expires", "0")
			}
			pagePath := strings.ToLower(p)
			if !strings.HasPrefix(pagePath, "/uploads/") {
				if strings.HasSuffix(pagePath, ".js") || strings.HasSuffix(pagePath, ".mjs") {
					ctx.Response().Header.Set("Content-Type", "application/javascript; charset=utf-8")
				} else if strings.HasSuffix(pagePath, ".css") {
					ctx.Response().Header.Set("Content-Type", "text/css; charset=utf-8")
				} else if strings.HasSuffix(pagePath, ".html") || strings.HasSuffix(pagePath, ".htm") {
					ctx.Response().Header.Set("Content-Type", "text/html; charset=utf-8")
				}
			}
			return ctx.Next()
		})

		// WebSocket 聊天（/ws）：支持经 WsAllowedOrigins 配置跨源白名单，默认仅允许同源升级
		chatCenter := PnWebSocket.NewPnChatCenter()
		chatCenter.AllowedOrigins = config.GetStringSlice("WsAllowedOrigins")
		chatCenter.UseWebSocket(app)
	}

	// -------------------------------------------------------------------------
	// 业务路由加载
	// -------------------------------------------------------------------------

	// 按配置里的 LoadRuters 建各组路由：每一项是一组的名字和地址前缀（例如 web → /web）
	var LoadRuters []router.RouterItem
	// 这里的 err 是 if 自己的（:=），不动上面那个：这一处只记日志、接着往下走
	if err := config.UnmarshalKey("LoadRuters", &LoadRuters); err != nil {
		log.Errorln("LoadRuters 配置出错:", err.Error())
	}
	for _, v := range LoadRuters {
		LRouter := sys_routers.SysRouter{
			Item: &v,
		}
		// 每一组路由都要登录；不用登录的页面在注册时声明（routers.RegisterPublicController）
		LRouter.Auth = sys_middleware.IsAuthenticated
		core.GConfig.Routers = append(core.GConfig.Routers, &LRouter)
	}

	// -------------------------------------------------------------------------
	// 静态文件配置（Setup）
	// 注意：静态路由注册在业务路由之后，作为 SPA 兜底；
	// 若提前注册，"/" 通配可能拦截 API 请求
	// -------------------------------------------------------------------------

	core.GConfig.Setup = func(app *fiber.App) {
		// 访问 /mgr（不带末尾斜杠）时跳到 /mgr/，保证管理前端地址和静态资源路径一致；
		// Fiber 默认不区分末尾斜杠，必须核对 ctx.Path() == "/mgr" 再跳，避免 /mgr/ 死循环。
		app.Get("/mgr", func(ctx fiber.Ctx) error {
			if ctx.Path() == "/mgr" {
				target := "/mgr/"
				if q := string(ctx.Request().URI().QueryString()); q != "" {
					target += "?" + q
				}
				return ctx.Redirect().Status(fiber.StatusMovedPermanently).To(target)
			}
			return ctx.Next()
		})
		app.Use("/", static.New("./public"))
		// 上传目录支持图片/PDF 等常规文件正常在线预览；仅对可能触发存储型 XSS 的活动内容后缀强制附件下载并叠加 sandbox CSP
		app.Use("/uploads", static.New("./uploads", static.Config{
			ModifyResponse: func(c fiber.Ctx) error {
				c.Set("X-Content-Type-Options", "nosniff")
				if isActiveContentPath(c.Path()) {
					c.Set("Content-Disposition", "attachment")
					c.Set("Content-Security-Policy", "default-src 'none'; sandbox")
				}
				return nil
			},
		}))
	}

	// -------------------------------------------------------------------------
	// 启动服务
	// -------------------------------------------------------------------------

	// Boot 一直到收到退出信号、退出流程走完才返回 nil；返回错误是启动失败（原因它已经记进日志）
	err = core.Boot(core.GConfig, func() error {
		// 退出时要做的清理放在这里：收到退出信号、定时任务和常驻协程全部结束之后执行。
		// 这时 HTTP 还在线，不要释放请求处理还要用的东西
		return nil
	})
}

// isActiveContentPath 判断路径后缀是否属于浏览器可能主动执行脚本的危险文件类型（用于 /uploads 针对性防存储型 XSS，不影响图片/PDF 在线预览）。
func isActiveContentPath(p string) bool {
	lp := strings.ToLower(p)
	for _, ext := range []string{".html", ".htm", ".xhtml", ".svg", ".svgz", ".xml", ".js", ".mjs", ".swf"} {
		if strings.HasSuffix(lp, ext) {
			return true
		}
	}
	return false
}

// isRateLimitSkippedPath 判断路径是否为纯前端静态资源，避免 SPA 页面首次并发加载资源误触限流。
// 注：/livez 与 /readyz 注册在 PreSetup 之前，本身不会经过限流中间件。
func isRateLimitSkippedPath(p string) bool {
	lp := strings.ToLower(p)
	for _, ext := range []string{
		".js", ".mjs", ".css", ".map",
		".png", ".jpg", ".jpeg", ".gif", ".svg", ".ico", ".webp",
		".woff", ".woff2", ".ttf", ".eot",
	} {
		if strings.HasSuffix(lp, ext) {
			return true
		}
	}
	return false
}
