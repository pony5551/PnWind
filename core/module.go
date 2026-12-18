package core

import (
	"context"

	"github.com/pony5551/PnWind/core/pnmigrate"

	"github.com/gofiber/fiber/v3"
)

// Module 是 PnWind 业务模块的最小契约接口。
// 模块按需实现下列可选生命周期接口即可被 core.Boot 自动编排，无需空实现冗余方法：
//   - Initializer：在路由挂载前初始化自身（注册页面控制器、系统扩展、事件钩子、定时任务等）
//   - RouteRegistrar：在业务路由之后、静态兜底之前挂载自定义 Fiber 路由
//   - Starter：在全部路由和服务插件就绪后、开始监听端口前启动模块自身逻辑
//   - Stopper：在优雅退出阶段（Tasks.Stop 之后、HTTP Shutdown 之前）按注册逆序无超时收尾
type Module interface {
	Name() string
}

// Initializer 模块初始化阶段接口。按模块注册顺序在 Boot 早期执行。
type Initializer interface {
	Init(app *App) error
}

// RouteRegistrar 模块自定义路由挂载接口。在业务路由组之后、静态文件兜底之前执行。
type RouteRegistrar interface {
	RegisterRoutes(app *App, fiberApp *fiber.App) error
}

// Starter 模块启动阶段接口。在全部路由与服务插件准备就绪后、开始接收连接前执行。
type Starter interface {
	Start(ctx context.Context, app *App) error
}

// Stopper 模块优雅停止接口。按模块注册逆序执行，遵循无超时绝对等待原则。
type Stopper interface {
	Stop(ctx context.Context) error
}

// MigrationProvider 模块 SQL 迁移源提供接口。
// 模块通过 embed.FS 返回本命名空间的 SQL 迁移源，由 App.RunMigrations / BaselineMigrations / MigrationStatus 统一调度。
type MigrationProvider interface {
	Migrations() []pnmigrate.Source
}
