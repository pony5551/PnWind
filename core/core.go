package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core/cache"
	"github.com/pony5551/PnWind/core/clustersync"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pnlibs"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pntask"
	"github.com/pony5551/PnWind/core/router"
	"github.com/pony5551/PnWind/core/service"

	"github.com/gofiber/fiber/v3"
)

// BuildVersion 是构建版本号，默认 "2.0.0"，可在编译期通过 -ldflags "-X github.com/pony5551/PnWind/core.BuildVersion=..." 覆盖。
var BuildVersion = "2.0.0"

// Fiber HTTP 连接层的安全默认值：
//   - BodyLimit 限制单次请求的整包内存缓冲上限，避免未鉴权大请求导致 OOM
//   - ReadTimeout / WriteTimeout / IdleTimeout 防止 Slowloris 慢连接占用资源，
//     同时确保 fasthttp 在无超时 app.Shutdown() 期间能让 Keep-Alive 空闲连接自然收敛退出
//   - Immutable 避免 fasthttp 零拷贝缓冲区在跨协程或长生命周期结构中被后续请求覆写
const (
	defaultBodyLimit    = 10 * 1024 * 1024 // 10MB，覆盖常规中后台 JSON、表单与中小附件请求
	defaultReadTimeout  = 30 * time.Second
	defaultWriteTimeout = 60 * time.Second
	defaultIdleTimeout  = 60 * time.Second
	defaultConcurrency  = 64 * 1024
)

// NewSysConfig 创建一份带默认值的配置。全局的 GConfig 就是这样建出来的；测试时可以自己建一份，不碰全局。
func NewSysConfig() *SysConfig {
	conf := SysConfig{
		ProcessDone:    make(chan bool, 1),
		Conf:           nil,
		DeviceId:       0,
		ServerAddr:     ":3000",
		ServerVersion:  BuildVersion,
		SysApiEnabled:  true,
		OpenDataDelete: false,
		Debug:          false,
		Fiber: fiber.Config{
			// Fiber v3：Prefork / Network 已从 Config 移到 ListenConfig
			// （EnablePrefork / ListenerNetwork），此处不再设置。
			CaseSensitive: false,
			StrictRouting: false,
			Immutable:     true, // 防 fasthttp 零拷贝复用导致跨请求串数据；极致性能场景可显式关闭
			BodyLimit:     defaultBodyLimit,
			ReadTimeout:   defaultReadTimeout,
			WriteTimeout:  defaultWriteTimeout,
			IdleTimeout:   defaultIdleTimeout,
			Concurrency:   defaultConcurrency,
			ServerHeader:  "",
			AppName:       "PnWind v" + BuildVersion,
		},
		IdGen:          nil,
		Tasks:          pntask.NewManager(),
		DB:             database.NewManager(),
		PagePool:       pnlibs.NewPnObjects[string, *pnlibs.PnObjects[string, any]](pnlibs.NewStringHash()),
		Routers:        []router.Router{},
		Services:       []service.Service{},
		Modules:        []Module{},
		SysConfigCache: pnlibs.NewPnObjects[string, string](pnlibs.NewStringHash()),
		Cache:          cache.Default(),
		ClusterSync:    clustersync.Default(),
		SysExtension:   pnlibs.NewPnObjects[string, any](pnlibs.NewStringHash()),
	}
	// 雪花 ID 生成器不在这里建，也不用在这里读配置：这个函数在包初始化时就执行，比 main 早。
	// 节点号 DeviceId 要等 main 读完配置才有，生成器由 Boot 第 1 步按它创建
	return &conf
}

// -------------------------------------------------------------------------
// 全局变量
// -------------------------------------------------------------------------

var GConfig = NewSysConfig()

// -------------------------------------------------------------------------
// Boot 服务启动入口
//
// 执行顺序：
//   1. 雪花ID生成器初始化与业务模块 Init
//   2. Fiber 实例创建（若调用方显式配置了 Fiber.Views 则保留使用，不再默认挂载模板引擎），注册健康检查，挂基础中间件（请求编号、访问日志、panic 兜底），见 middleware.go
//   3. PreSetup 执行（全局中间件：压缩、限流等）
//   4. 业务路由注册（web / api）与模块自定义路由挂载
//   5. Setup 执行（静态文件兜底路由；走到这一步的请求不记访问日志）
//   6. 安装服务插件（Services，见 core/service）并启动模块 Starter
//   7. 启动监听（配置里开了 ProxyProtocol 时解析 PROXY 协议头）和性能剖析（配置了 PprofAddr 才开），见 listen.go
//   8. 等服务开始接收连接后，开始任务调度（见 pntask），
//      等退出信号，优雅关闭（每一步都等到做完，不设超时）：
//      等定时任务、常驻协程（服务插件常驻的部分也是常驻协程）全部结束 → 模块 Stop → exitFn → 停 HTTP、断开数据库 → 停性能剖析
//
// 退出信号到第 9 步才登记：在这之前（服务还在启动）收到退出信号，进程按系统默认立刻结束。
//
// 返回错误是启动失败（第 1、7、8 步，原因已经记进日志），main 据此让进程以非零退出码结束；
// 返回 nil 是服务启动过，收到退出信号、退出流程走完了。
// -------------------------------------------------------------------------

func Boot(c *SysConfig, exitFn func() error) error {
	// 不管从哪一步返回，都先等任务管理器停下，再停雪花 ID 生成器。
	// 正常退出时任务管理器在退出清单里已经停过，这里不用再等；启动失败从中途返回时，
	// Boot 之前就启动的常驻协程、手动触发的任务照样等它们做完（不设超时）
	defer func() {
		c.Tasks.Stop()
		if c.IdGen != nil {
			c.IdGen.Stop()
		}
	}()

	var err error
	// 初始化雪花id生成器
	err = c.initIdGen()
	if err != nil {
		log.Errorln("Boot Error:", err.Error())
		return err
	}

	// 若配置启用 PostgreSQL 原生 LISTEN/NOTIFY 且尚未手动注入自定义总线，则在模块 Init 前完成初始化
	if c.ClusterSyncMode == "pg" && c.ClusterSyncBus().Mode() == "local" {
		pgBus, bErr := clustersync.NewPGNotifyBus(c.MainPool(), "")
		if bErr != nil {
			log.Errorf("Boot Error: 初始化 PostgreSQL 集群同步总线失败: %v", bErr)
			return bErr
		}
		c.SetClusterSync(pgBus)
	}

	// 按注册顺序初始化业务模块（可在 Init 中注册页面、扩展、事件钩子与定时任务）
	for _, m := range c.Modules {
		if initer, ok := m.(Initializer); ok {
			if err = initer.Init(c); err != nil {
				log.Errorf("Boot Error: 模块 [%s] Init 失败: %v", m.Name(), err)
				return err
			}
		}
	}

	// 请求体上限：调用方未显式设置时补默认值，不再硬编码覆盖调用方已设定的值
	if c.Fiber.BodyLimit <= 0 {
		c.Fiber.BodyLimit = defaultBodyLimit
	}
	// 校验并应用可选的 L7 HTTP 反向代理信任链（配置了 TrustProxyHeader 时必须有合法 TrustedProxies）
	if err = c.applyTrustProxyConfig(); err != nil {
		log.Errorln("Boot Error:", err)
		return err
	}
	app := fiber.New(c.Fiber)

	// 开启服务器
	// 健康检查：注册在基础中间件的前面，不经过鉴权，不记访问日志
	app.Get("/livez", livez)
	app.Get("/readyz", c.readyzHandler())
	// 基础中间件：panic 兜底 → 安全响应头 → 请求编号 → 访问日志 → panic 兜底，顺序不能换（见 middleware.go）
	app.Use(recoverPanic, securityHeaders, requestID, accessLog, recoverPanic)
	if c.PreSetup != nil {
		c.PreSetup(app)
	}

	//安装路由
	for _, iRouter := range c.Routers {
		pool := c.GetPagePool(iRouter.GetItem().Name)
		iRouter.Setup(app, pool)
	}
	// 模块自定义路由挂载（位于业务路由之后、静态文件兜底之前）
	for _, m := range c.Modules {
		if rr, ok := m.(RouteRegistrar); ok {
			if err = rr.RegisterRoutes(c, app); err != nil {
				log.Errorf("Boot Error: 模块 [%s] RegisterRoutes 失败: %v", m.Name(), err)
				return err
			}
		}
	}
	if c.Setup != nil {
		app.Use(noAccessLog) // 走到这一步的请求没有被任何一组路由接走，是冲着静态文件来的，不记访问日志
		c.Setup(app)
	}
	// 启动集群缓存失效同步总线（单机 LocalBus 为空操作，PG/Redis 模式在 Tasks.Go 中托管常驻监听协程）
	if err = c.ClusterSyncBus().Start(c.Tasks); err != nil {
		log.Errorf("Boot Error: 启动集群同步总线 [%s] 失败: %v", c.ClusterSyncBus().Mode(), err)
		return err
	}

	// 安装服务插件：按 Services 的顺序调各个插件的 Setup，插件在里面建好、启动自己（见 core/service）。
	// 放在开始接收连接之前：页面收到请求时各模块都已经建好。哪个出错就不往下走、不监听，
	// 已经登记的常驻协程由上面的 defer 等它们收尾
	for _, plugin := range c.Services {
		err := plugin.Setup(app)
		if err != nil {
			log.Errorln("Boot Error:", err)
			return err
		}
	}
	// 按注册顺序启动实现了 Starter 的业务模块；任一模块失败或后续监听失败时均按逆序无超时收尾
	startedModules := make([]Module, 0, len(c.Modules))
	modulesStopped := false
	stopModulesReverse := func() error {
		if modulesStopped {
			return nil
		}
		modulesStopped = true
		var stopErrs []error
		for i := len(startedModules) - 1; i >= 0; i-- {
			if stopper, ok := startedModules[i].(Stopper); ok {
				if serr := stopper.Stop(context.Background()); serr != nil {
					log.Errorf("模块 [%s] Stop 出错: %v", startedModules[i].Name(), serr)
					stopErrs = append(stopErrs, serr)
				}
			}
		}
		return errors.Join(stopErrs...)
	}
	defer func() {
		_ = stopModulesReverse()
	}()
	for _, m := range c.Modules {
		if starter, ok := m.(Starter); ok {
			if err = starter.Start(context.Background(), c); err != nil {
				log.Errorf("Boot Error: 模块 [%s] Start 失败: %v", m.Name(), err)
				return err
			}
		}
		startedModules = append(startedModules, m)
	}
	// 监听：配置里开了 ProxyProtocol 才解析 PROXY 协议头，而且只采用 ProxyTrusted 里的可信代理发来的（见 listen.go）。
	// 先监听再起协程：端口被占用、ProxyTrusted 写错时直接返回，不让进程带着一个没有 HTTP 的服务空等
	ln, err := listen(c.ServerAddr, c.ProxyProtocol, c.ProxyTrusted)
	if err != nil {
		log.Errorln("Boot Error:", err)
		return err
	}
	// 性能剖析：配置了 PprofAddr 才开，单独一个端口，只能是本机地址（见 listen.go）
	pprof, err := startPprof(c.PprofAddr)
	if err != nil {
		_ = ln.Close()
		log.Errorln("Boot Error:", err)
		return err
	}
	listenErr := make(chan error, 1)
	go func() {
		defer ln.Close()
		// 启动 Fiber 服务；无论在就绪前还是运行期间出现错误都立即记日志，防止 Ready 后运行期异常被静默吞掉
		lerr := app.Listener(ln)
		if lerr != nil {
			log.Errorln("app.Listen Error:", lerr)
		}
		listenErr <- lerr
	}()
	// 等服务开始接收连接，再去等退出信号：在这之前 Shutdown 关不掉监听（见 readyListener），
	// 退出会变成一边断开数据库、一边还在接收请求；若 Listener 在 Accept 前就失败，及时返回避免永久死锁
	select {
	case <-ln.Ready():
	case err = <-listenErr:
		_ = pprof.stop()
		if err == nil {
			err = fmt.Errorf("HTTP 服务在开始接收连接前意外退出")
			log.Errorln("app.Listen Error:", err)
		}
		return err
	}
	// 服务开始接收连接了，开始按时间表调度定时任务（见 pntask）
	c.Tasks.StartTask()

	// 监听信号与运行期主监听异常触发（MCH-04）：
	// 严格保留既有无超时优雅退出顺序（Tasks.Stop -> exitFn -> app.Shutdown & DB关闭 -> pprof.stop，守住优雅退出绝对等待红线）；
	// 若 app.Listener(ln) 在 ln.Ready() 之后于运行期意外退出，ExitWatch 会立即走同一套完整收尾并返回非 nil 错误，
	// 防止主进程停在僵尸态不退出。
	runErr := pnlibs.ExitWatch("core.Boot", listenErr,
		// 先停任务调度，一直等正在执行的定时任务和常驻协程全部结束（无超时）。这期间 HTTP 还在线
		func() error {
			c.Tasks.Stop()
			return nil
		},
		// 任务都结束了，先按逆序无超时停止各业务模块，再执行业务清理 exitFn
		stopModulesReverse,
		exitFn,
		func() error {
			// 先停 HTTP：不再接收新连接，一直等进行中的请求全部完成（无超时）
			err := app.Shutdown()
			// 再释放本次配置实例 c 的对象池和全部数据库连接池（不硬编码全局 GConfig，避免测试或多实例串清）
			c.PagePool.Range(func(_ string, pool *pnlibs.PnObjects[string, any]) bool {
				pool.Clear(nil)
				return true
			})
			if c.DB != nil {
				if dbErr := c.DB.Close(); dbErr != nil {
					log.Errorf("关闭数据库连接池出错: %v", dbErr)
				}
			}
			return err
		},
		// 最后停性能剖析：等正在进行的剖析做完（无超时）。留到最后，退出等得久的时候还能用它看卡在哪里
		pprof.stop,
	)

	log.Warnln("系统退出.")
	_ = log.Close()
	return runErr
}

// applyTrustProxyConfig 校验并装配 L7 HTTP 反向代理信任链到 Fiber 配置中。
// 开启 TrustProxyHeader 时强制要求配置合法的 TrustedProxies 网段/IP 且禁止与 ProxyProtocol 并用，
// 防止因遗漏 TrustProxy 白名单导致客户端伪造 X-Forwarded-For / X-Real-IP 绕过限流与审计。
func (c *SysConfig) applyTrustProxyConfig() error {
	header := strings.TrimSpace(c.TrustProxyHeader)
	if header == "" {
		return nil
	}
	if c.ProxyProtocol {
		return errors.New("ProxyProtocol 与 TrustProxyHeader 不能同时开启，请按部署架构二选一")
	}
	if len(c.TrustedProxies) == 0 {
		return errors.New("配置了 TrustProxyHeader，但没有配置 TrustedProxies（可信代理的 IP 或网段）")
	}
	if _, err := parseTrustedPrefixes("TrustedProxies", c.TrustedProxies); err != nil {
		return err
	}
	c.Fiber.TrustProxy = true
	c.Fiber.ProxyHeader = header
	c.Fiber.EnableIPValidation = true
	c.Fiber.TrustProxyConfig = fiber.TrustProxyConfig{
		Proxies: append([]string(nil), c.TrustedProxies...),
	}
	log.Printf("L7 反向代理信任链已开启，代理头: %s，可信代理: %v", header, c.TrustedProxies)
	return nil
}
