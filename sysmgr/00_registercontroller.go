// 文件职责：系统管理模块（sysmgr）的标准模块化装配入口，集中注册 8 个系统管理页面并提供底座 SQL 迁移源。
package sysmgr

import (
	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/pnmigrate"
	pnsql "github.com/pony5551/PnWind/sql"
	"github.com/pony5551/PnWind/syscore/routers"
)

type mgrModule struct {
	poolName string
}

var (
	_ core.Initializer       = (*mgrModule)(nil)
	_ core.MigrationProvider = (*mgrModule)(nil)
)

// Module 返回 PnWind 内置系统管理模块（8 个管理页 + 底座 SQL 迁移源）。
func Module(poolName ...string) core.Module {
	pool := "web"
	if len(poolName) > 0 && poolName[0] != "" {
		pool = poolName[0]
	}
	return &mgrModule{poolName: pool}
}

func (m *mgrModule) Name() string { return "pnwind.sysmgr" }

func (m *mgrModule) Init(app *core.App) error {
	Register(app, m.poolName)
	return nil
}

// Migrations 返回 PnWind 底座标准建表与初始数据迁移源（namespace="pnwind"）。
func (m *mgrModule) Migrations() []pnmigrate.Source {
	return []pnmigrate.Source{pnsql.BaseSource()}
}

// Register 将 8 个系统管理页面控制器显式注册到指定应用容器的路由池。
func Register(app *core.App, poolName string) {
	if app == nil {
		app = core.GConfig
	}
	if poolName == "" {
		poolName = "web"
	}
	// 集中在这里注册：一个页面一段，新增页面在这里加一段。
	{
		pagePath := "/sysmgr/sysset/sysadmin"
		LController := &SysAdminCont{}
		LController.CntlrParentName = "系统设置"
		LController.CntlrName = "管理员管理"
		routers.RegisterController(app, poolName, pagePath, LController)
	}
	{
		pagePath := "/sysmgr/sysset/sysrole"
		LController := &SysRoleCont{}
		LController.CntlrParentName = "系统管理"
		LController.CntlrName = "角色管理"
		routers.RegisterController(app, poolName, pagePath, LController)
	}
	{
		pagePath := "/sysmgr/sysset/sysmenus"
		LController := &SysMenusCont{}
		LController.CntlrParentName = "系统设置"
		LController.CntlrName = "菜单管理"
		// 前端启动后通过 GET 拉取主菜单；syncpreview / syncapply 在控制器内严格限定仅 superadmin 可调用
		routers.RegisterController(app, poolName, pagePath, LController).
			AllowGet("getmainmenu").
			LoginOnly("getmainmenu", "syncpreview", "syncapply")
	}
	{
		pagePath := "/sysmgr/sysset/sysdept"
		LController := &SysDeptCont{}
		LController.CntlrParentName = "系统设置"
		LController.CntlrName = "部门管理"
		routers.RegisterController(app, poolName, pagePath, LController)
	}
	{
		pagePath := "/sysmgr/sysset/sysconfigs"
		LController := &SysConfigsCont{}
		LController.CntlrParentName = "系统设置"
		LController.CntlrName = "基础设置"
		// getsysconfig 登录后免权读公开分组；schemaget / schemasave 在控制器内按 m_sysconfigs:list / edit 鉴权
		routers.RegisterController(app, poolName, pagePath, LController).
			AllowGet("getsysconfig", "schemaget").
			LoginOnly("getsysconfig", "schemaget", "schemasave")
	}
	{
		pagePath := "/sysmgr/dashboard"
		LController := &SysDashboardCont{}
		LController.CntlrParentName = "工作台"
		LController.CntlrName = "系统概览"
		// 登录后按用户通道（管理员/普通用户）返回各自隔离的工作台数据
		routers.RegisterController(app, poolName, pagePath, LController).
			AllowGet("overview").
			LoginOnly("overview")
	}
	{
		pagePath := "/sysmgr/sysset/systokenlist"
		LController := &SysTokenListCont{}
		LController.CntlrParentName = "系统设置"
		LController.CntlrName = "在线用户"
		routers.RegisterController(app, poolName, pagePath, LController)
	}
	{
		pagePath := "/sysmgr/syslog/syslogopt"
		LController := &SysLogOptCont{}
		LController.CntlrParentName = "系统日志"
		LController.CntlrName = "操作日志"
		routers.RegisterController(app, poolName, pagePath, LController)
	}
	{
		pagePath := "/sysmgr/sysuser/sysusers"
		LController := &SysUsersCont{}
		LController.CntlrParentName = "用户管理"
		LController.CntlrName = "用户列表"
		routers.RegisterController(app, poolName, pagePath, LController)
	}
}
