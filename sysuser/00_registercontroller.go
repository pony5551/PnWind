// 文件职责：用户端（menu_class 1）页面模块的标准装配入口。
// 导出 Module() 与 Register(app, poolName)，供主程序按需选择是否启用普通用户个人中心页面。
package sysuser

import (
	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/syscore/routers"
)

type userModule struct {
	poolName string
}

var _ core.Initializer = (*userModule)(nil)

// Module 返回普通用户端模块（默认注册到 "web" 路由池）。
func Module(poolName ...string) core.Module {
	pool := "web"
	if len(poolName) > 0 && poolName[0] != "" {
		pool = poolName[0]
	}
	return &userModule{poolName: pool}
}

func (m *userModule) Name() string { return "pnwind.sysuser" }

func (m *userModule) Init(app *core.App) error {
	Register(app, m.poolName)
	return nil
}

// Register 将普通用户端页面控制器显式注册到指定应用容器的路由池。
func Register(app *core.App, poolName string) {
	if app == nil {
		app = core.GConfig
	}
	if poolName == "" {
		poolName = "web"
	}
	{
		// 用户的个人中心：要登录，权限键 m_myprofile:<act>，菜单行在用户菜单（menu_class 1）里
		pagePath := "/sysuser/myprofile"
		LController := &MyProfileCont{}
		LController.CntlrParentName = "用户端"
		LController.CntlrName = "个人中心"
		routers.RegisterController(app, poolName, pagePath, LController, routers.WithMenuClass(1))
	}
}
