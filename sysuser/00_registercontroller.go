// 文件职责：用户端（menu_class 1）页面控制器的集中注册入口。
// 在包初始化阶段将普通用户个人中心注册到 web 路由池；上层应用如需增加用户端业务页面，可在此包或独立扩展文件中注册。
package sysuser

import (
	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/syscore/routers"
)

// init 在程序启动装配路由前，将用户端受鉴权保护的页面控制器注册到全局路由表。
func init() {
	poolName := "web"
	// 集中在这里注册：一个页面一段，新增页面在这里加一段。
	// 花括号只是为了让每一段都能用 pagePath、LController 这两个名字。
	{
		// 用户的个人中心：要登录，权限键 m_myprofile:<act>，菜单行在用户菜单（menu_class 1）里
		pagePath := "/sysuser/myprofile"
		LController := &MyProfileCont{}
		LController.CntlrParentName = "用户端"
		LController.CntlrName = "个人中心"
		routers.RegisterController(core.GConfig, poolName, pagePath, LController)
	}
}
