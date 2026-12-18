// Package todo 演示如何作为独立 Go 业务模块接入 PnWind v2 底座：
//   - 实现 core.Module / Initializer / MigrationProvider / RouteRegistrar / Starter / Stopper
//   - 通过 routers.RegisterController + WithPermPrefix 注册业务页面（不与底座或其他模块冲突）
//   - 通过 utils.QueryPage[T] 一行实现标准分页查询
//   - 通过 core.RegisterExt 注册类型安全模块扩展，并通过 syscore/hooks 订阅管理员登录事件
package todo

import (
	"context"
	"embed"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/pnmigrate"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/settings"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
)

//go:embed migrations/*.sql
var migrationFS embed.FS

// Ext 对外暴露的模块扩展能力，供其他业务模块经 core.GetExt[*todo.Ext](app, "demo.todo") 安全调用。
type Ext struct {
	Version string
}

// TodoItem 示例实体。
type TodoItem struct {
	ID        int64     `db:"id"         json:"id"`
	Title     string    `db:"title"      json:"title"`
	Done      bool      `db:"done"       json:"done"`
	OwnerID   string    `db:"owner_id"   json:"owner_id"`
	CreatedAt time.Time `db:"created_at" json:"created_at"`
}

// TodoSearchParams 示例分页检索入参。
type TodoSearchParams struct {
	Keyword     string `json:"keyword"     default:""  trim:"true"`
	CurrentPage int64  `json:"currentPage" default:"1" validate:"gte=0,lte=100000" label:"当前页码"`
	PageSize    int64  `json:"pageSize"    default:"20" validate:"gte=0,lte=1000"  label:"每页条数"`
}

// TodoCont 示例控制器。
type TodoCont struct {
	controller.ControllerBase
}

// Page_list 使用泛型 utils.QueryPage[TodoItem] 分页查询待办事项。
func (c *TodoCont) Page_list(pnctx *pncontext.PnContext) error {
	var params TodoSearchParams
	if err := pnctx.Bind(&params); err != nil {
		return err
	}
	where := " WHERE 1=1"
	args := map[string]any{}
	if params.Keyword != "" {
		where += ` AND title LIKE :kw ESCAPE '\'`
		args["kw"] = utils.EscapeLikeParam(params.Keyword)
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	page, err := utils.QueryPage[TodoItem](
		ctx,
		pnctx.DB,
		"SELECT COUNT(*) FROM db_demo_todo"+where,
		"SELECT id, title, done, owner_id, created_at FROM db_demo_todo"+where+" ORDER BY id DESC LIMIT :limit OFFSET :offset",
		args,
		utils.PageParams{CurrentPage: params.CurrentPage, PageSize: params.PageSize},
	)
	if err != nil {
		return err
	}
	return pnctx.RespOK(page, "")
}

type todoModule struct {
	unsubLogin func()
}

// Module 返回示例待办业务模块。
func Module() core.Module {
	return &todoModule{}
}

func (m *todoModule) Name() string { return "demo.todo" }

// Migrations 提供本模块独立的命名空间 SQL 迁移源，与底座命名空间完全隔离。
func (m *todoModule) Migrations() []pnmigrate.Source {
	return []pnmigrate.Source{
		{Namespace: "demo_todo", FS: migrationFS, Dir: "migrations"},
	}
}

func (m *todoModule) Init(app *core.App) error {
	ctrl := &TodoCont{}
	ctrl.CntlrParentName = "业务演示"
	ctrl.CntlrName = "待办事项"

	// 通过 WithPermPrefix 指定独立权限前缀，彻底避免跨模块末段路径碰撞
	routers.RegisterController(app, "web", "/biz/demo/todo", ctrl,
		routers.WithPermPrefix("m_demo_todo"),
		routers.WithMenuClass(0),
	).AuditActs("add", "edit", "del")

	// 注册强类型扩展供其他模块查询
	core.RegisterExt(app, "demo.todo", &Ext{Version: "1.0.0"})

	// 注册模块专属 Schema 配置分组（自动在管理端「基础设置」呈现独立标签页）
	settings.Default.RegisterGroup(settings.GroupSpec{
		Code:        "demo_todo",
		Title:       "待办模块设置",
		Description: "示例业务模块通过 syscore/settings 动态注册的配置分组",
		Order:       50,
		Fields: []settings.FieldSpec{
			{Key: "max_items", Label: "单用户待办上限", Type: settings.FieldInt, Default: "100", Required: true},
			{Key: "allow_share", Label: "允许跨人协作", Type: settings.FieldBool, Default: "0"},
		},
	})

	// 订阅底座多播事件总线
	m.unsubLogin = hooks.Default.OnAfterAdminLogin(func(_ context.Context, ev hooks.AuthEvent) {
		log.Printf("[demo.todo] 管理员 %s 通过 %s 登录成功（IP=%s）", ev.UserID, ev.Source, ev.IP)
	})
	return nil
}

func (m *todoModule) RegisterRoutes(_ *core.App, fiberApp *fiber.App) error {
	fiberApp.Get("/api/demo/todo/ping", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{"ok": true, "module": "demo.todo"})
	})
	return nil
}

func (m *todoModule) Start(_ context.Context, _ *core.App) error {
	log.Println("[demo.todo] 业务模块已启动")
	return nil
}

func (m *todoModule) Stop(_ context.Context) error {
	if m.unsubLogin != nil {
		m.unsubLogin()
	}
	log.Println("[demo.todo] 业务模块已优雅停止")
	return nil
}
