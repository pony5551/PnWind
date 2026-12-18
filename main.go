package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"
	_ "time/tzdata" // 把时区数据编进程序：精简的容器镜像里没有时区文件，不带的话设了环境变量 TZ 也还是 UTC

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pnpartmgr"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/sysauth"
	authmodels "github.com/pony5551/PnWind/sysauth/models"
	"github.com/pony5551/PnWind/syscore/PnWebSocket"
	sys_middleware "github.com/pony5551/PnWind/syscore/middleware"
	sys_routers "github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr"
	"github.com/pony5551/PnWind/sysuser"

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

	app := core.GConfig

	// -------------------------------------------------------------------------
	// 1. 配置文件与环境变量加载（PNWIND_* 环境变量优先级高于 dbconfig.json）
	// -------------------------------------------------------------------------
	if err = app.LoadConfig("./conf/dbconfig.json"); err != nil {
		log.Errorln(err)
		return
	}
	if err = app.ApplyConfig(); err != nil {
		log.Errorln(err)
		return
	}
	app.Fiber.ErrorHandler = utils.ErrorHandler
	if hours := app.ConfigInt("TokenLifeHours", "PNWIND_TOKEN_LIFE_HOURS", 0); hours > 0 {
		sys_middleware.TokenLife = time.Duration(hours) * time.Hour
	}
	utils.SetAllowLegacyMD5(app.ConfigBool("PwdAllowLegacyMD5", "PNWIND_PWD_ALLOW_LEGACY_MD5", true))
	log.Println("时区:", time.Now().Format("MST -07:00"))

	// -------------------------------------------------------------------------
	// 2. 装配内置模块（认证、系统管理、用户端）
	// -------------------------------------------------------------------------
	app.Use(
		sysauth.Module(),
		sysmgr.Module(),
		sysuser.Module(),
	)

	// -------------------------------------------------------------------------
	// 3. 数据库连接池初始化
	// -------------------------------------------------------------------------
	if err = app.InitDbPool(); err != nil {
		log.Errorln("连接数据库出错:", err)
		return
	}

	// 支持独立数据库迁移命令行：PnWind migrate status | up | baseline
	if len(os.Args) >= 3 && os.Args[1] == "migrate" {
		err = runMigrateCLI(app, os.Args[2])
		if err != nil {
			log.Errorln(err)
		}
		return
	}

	// 登录令牌的签名密钥：不写在代码里，支持 JwtSecret 配置或 PNWIND_JWT_SECRET 环境变量
	authmodels.SecretKey = app.ConfigString("JwtSecret", "PNWIND_JWT_SECRET", "")
	if len(authmodels.SecretKey) < 32 {
		err = errors.New("配置文件里的 JwtSecret（或环境变量 PNWIND_JWT_SECRET）没有配置，或者不足 32 个字符")
		log.Errorln(err)
		return
	}

	// 可选启动期自动迁移（默认关闭，仅建议开发或单机自动部署开启）
	if app.AutoMigrate {
		if _, err = app.RunMigrations(context.Background()); err != nil {
			log.Errorln("自动执行数据库迁移失败:", err)
			return
		}
	}

	// 取主库（db1），配置里没有它就不启动
	DBOne, err := app.GetMainDB()
	if err != nil {
		log.Errorln("初始化DBOne错误:", err.Error())
		return
	}

	// -------------------------------------------------------------------------
	// 4. 系统参数与分区表管理
	// -------------------------------------------------------------------------
	if err = utils.LoadSysConfig(DBOne, app.SysConfigCache); err != nil {
		log.Errorln(err.Error())
		return
	}

	partTables := []string{"db_demo_partition"}
	pm := pnpartmgr.NewPnPartitionManager(DBOne)
	_ = pm.CheckPartitionsAll(partTables, 3, 1)
	if err = app.Tasks.AddTask(pntask.NewTask("检查分区", "0 0 3 * * *", func(ctx context.Context) error {
		return pm.CheckPartitionsAll(partTables, 3, 1)
	})); err != nil {
		log.Errorln("登记检查分区的定时任务出错:", err)
		return
	}

	// -------------------------------------------------------------------------
	// 5. 服务插件与 HTTP 中间件 / 路由 / 静态资源
	// -------------------------------------------------------------------------
	app.Services = append(app.Services,
		authservice.Plugin{}, // 登录增强（LDAP/OIDC、受信浏览器与过期令牌清理）
	)

	rateLimit := app.ConfigInt("RateLimitPerMin", "PNWIND_RATE_LIMIT_PER_MIN", 0)
	wsAllowedOrigins := app.ConfigStringSlice("WsAllowedOrigins", "PNWIND_WS_ALLOWED_ORIGINS", nil)

	app.PreSetup = func(fiberApp *fiber.App) {
		fiberApp.Use(compress.New())

		if rateLimit > 0 {
			fiberApp.Use(limiter.New(limiter.Config{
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

		// 首页不缓存；仅对非 /uploads/ 路径下的精确静态后缀补 utf-8 Content-Type
		fiberApp.Use(func(ctx fiber.Ctx) error {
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

		chatCenter := PnWebSocket.NewPnChatCenter()
		chatCenter.AllowedOrigins = wsAllowedOrigins
		chatCenter.UseWebSocket(fiberApp)
	}

	// 按配置加载路由分组（优先 LoadRouters，平滑兼容 LoadRuters）
	routerItems, rErr := app.RouterConfigs()
	if rErr != nil {
		log.Errorln(rErr)
	}
	for _, v := range routerItems {
		item := v
		app.Routers = append(app.Routers, &sys_routers.SysRouter{
			Item: &item,
			Auth: sys_middleware.IsAuthenticated,
			App:  app,
		})
	}

	app.Setup = func(fiberApp *fiber.App) {
		fiberApp.Get("/mgr", func(ctx fiber.Ctx) error {
			if ctx.Path() == "/mgr" {
				target := "/mgr/"
				if q := string(ctx.Request().URI().QueryString()); q != "" {
					target += "?" + q
				}
				return ctx.Redirect().Status(fiber.StatusMovedPermanently).To(target)
			}
			return ctx.Next()
		})
		fiberApp.Use("/", static.New("./public"))
		fiberApp.Use("/uploads", static.New("./uploads", static.Config{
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
	// 6. 启动服务并等待优雅退出
	// -------------------------------------------------------------------------
	err = app.Run(func() error {
		return nil
	})
}

func runMigrateCLI(app *core.App, action string) error {
	ctx := context.Background()
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "status":
		items, err := app.MigrationStatus(ctx)
		if err != nil {
			return err
		}
		for _, it := range items {
			state := "PENDING"
			if it.Applied {
				state = "APPLIED"
				if it.ChecksumMismatch {
					state = "MISMATCH"
				}
			}
			fmt.Printf("%-10s %-16s %s_%s\n", state, it.Namespace, it.Version, it.Name)
		}
		return nil
	case "up":
		applied, err := app.RunMigrations(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("迁移完成，本次应用 %d 条\n", len(applied))
		return nil
	case "baseline":
		recorded, err := app.BaselineMigrations(ctx)
		if err != nil {
			return err
		}
		fmt.Printf("基线登记完成，本次记录 %d 条\n", len(recorded))
		return nil
	default:
		return fmt.Errorf("不支持的迁移子命令 %q，可用：status / up / baseline", action)
	}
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
