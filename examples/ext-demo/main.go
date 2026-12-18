// 示例程序：演示下游业务项目如何直接导入 PnWind 底座并挂载自定义业务模块（todo.Module()）。
package main

import (
	"context"
	"errors"
	"os"

	"github.com/pony5551/PnWind/core"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/examples/ext-demo/todo"
	"github.com/pony5551/PnWind/sysauth"
	authmodels "github.com/pony5551/PnWind/sysauth/models"
	sys_middleware "github.com/pony5551/PnWind/syscore/middleware"
	sys_routers "github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/service/authservice"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr"
	"github.com/pony5551/PnWind/sysuser"
)

func main() {
	var err error
	defer func() {
		if err != nil {
			os.Exit(1)
		}
	}()

	app := core.GConfig
	if err = app.LoadConfig("./conf/dbconfig.json"); err != nil {
		log.Errorln(err)
		return
	}
	if err = app.ApplyConfig(); err != nil {
		log.Errorln(err)
		return
	}
	app.Fiber.ErrorHandler = utils.ErrorHandler

	authmodels.SecretKey = app.ConfigString("JwtSecret", "PNWIND_JWT_SECRET", "")
	if len(authmodels.SecretKey) < 32 {
		err = errors.New("JwtSecret 未配置或不足 32 个字符")
		log.Errorln(err)
		return
	}

	// 1. 组合装配底座模块 + 自定义业务模块
	app.Use(
		sysauth.Module(),
		sysmgr.Module(),
		sysuser.Module(),
		todo.Module(),
	)

	// 2. 初始化数据库并按命名空间执行迁移（先 pnwind，再 demo_todo）
	if err = app.InitDbPool(); err != nil {
		log.Errorln(err)
		return
	}
	if app.AutoMigrate {
		if _, err = app.RunMigrations(context.Background()); err != nil {
			log.Errorln(err)
			return
		}
	}

	db, err := app.GetMainDB()
	if err != nil {
		log.Errorln(err)
		return
	}
	if err = utils.LoadSysConfig(db, app.SysConfigCache); err != nil {
		log.Errorln(err)
		return
	}

	// 3. 挂载服务插件与路由分组
	app.Services = append(app.Services, authservice.Plugin{})
	items, _ := app.RouterConfigs()
	for _, v := range items {
		item := v
		app.Routers = append(app.Routers, &sys_routers.SysRouter{
			Item: &item,
			Auth: sys_middleware.IsAuthenticated,
			App:  app,
		})
	}

	// 4. 启动服务并等待优雅退出
	err = app.Run(nil)
}
