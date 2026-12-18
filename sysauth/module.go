// 文件职责：认证模块（sysauth）的标准模块化装配入口。
// 导出 Module() 与 Register(app, poolName)，供主程序或外部下游工程通过 app.Use(sysauth.Module()) 显式装配，
// 不依赖隐式 init() 副作用污染全局容器。
package sysauth

import (
	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/syscore/routers"
)

type authModule struct {
	poolName string
}

var _ core.Initializer = (*authModule)(nil)

// Module 返回认证与管理员个人中心模块（默认注册到 "web" 路由池）。
// 包含：管理员登录退出（/sysauth/auth）、普通用户登录（/sysuser/auth）、管理员个人中心（/sysauth/profile）。
func Module(poolName ...string) core.Module {
	pool := "web"
	if len(poolName) > 0 && poolName[0] != "" {
		pool = poolName[0]
	}
	return &authModule{poolName: pool}
}

func (m *authModule) Name() string { return "pnwind.sysauth" }

func (m *authModule) Init(app *core.App) error {
	Register(app, m.poolName)
	return nil
}

// Register 将认证与管理员个人中心控制器显式注册到指定应用容器的路由池。
func Register(app *core.App, poolName string) {
	if app == nil {
		app = core.GConfig
	}
	if poolName == "" {
		poolName = "web"
	}
	{
		// 登录、退出、OIDC 流程不用登录就能调；仅对浏览器整页跳转的 OIDC 登录与回调显式开放 GET
		authCont := &UserAuthCont{}
		authCont.CntlrParentName = "认证中心"
		authCont.CntlrName = "管理员登录"
		routers.RegisterPublicController(app, poolName, "/sysauth/auth", authCont).
			AllowGet("oidclogin", "oidccallback")
	}
	{
		// 普通用户登录（/sysuser/auth）
		userLoginCont := &LoginCont{}
		userLoginCont.CntlrParentName = "用户端"
		userLoginCont.CntlrName = "用户登录"
		routers.RegisterPublicController(app, poolName, "/sysuser/auth", userLoginCont)
	}
	{
		// 管理员个人中心（权限键 m_profile:<act>，管理菜单 menu_class=0）
		profileCont := &ProfileCont{}
		profileCont.CntlrParentName = "个人中心"
		profileCont.CntlrName = "管理员个人中心"
		routers.RegisterController(app, poolName, "/sysauth/profile", profileCont, routers.WithMenuClass(0))
	}
}
