package routers

import (
	"net/http"
	"testing"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/router"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

type testSampleCont struct {
	controller.ControllerBase
}

func (c *testSampleCont) Page_getinfo(pnctx *pncontext.PnContext) error {
	return pnctx.RespOK("ok", "")
}

func (c *testSampleCont) Page_del(pnctx *pncontext.PnContext) error {
	return pnctx.RespOK("deleted", "")
}

// TestRegisterControllerBaseNameCollisionPanics 验证同一路由组内不同路径注册相同末段名时启动期直接 panic，
// 同时允许跨路由组（web 与 api）及公开页面独立注册不误碰撞。
func TestRegisterControllerBaseNameCollisionPanics(t *testing.T) {
	cfg := core.NewSysConfig()
	RegisterController(cfg, "web", "/modA/item", &testSampleCont{})
	// 不同路由组与公开页面不应互相冲突
	RegisterController(cfg, "api", "/v1/item", &testSampleCont{})
	RegisterPublicController(cfg, "web", "/pub/item", &testSampleCont{})

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("同一路由组内不同路径注册相同末段名 item 应当 panic 拦截碰撞")
		}
	}()
	RegisterController(cfg, "web", "/modB/item", &testSampleCont{})
}

// TestSysRouterPostOnlyAndAllowGetAndDebugIndex 验证默认仅允许 POST、显式 AllowGet 才允许 GET、非白名单 GET 返回 405，
// 以及 GET /web/ 路由索引页在 Debug=false 时隐藏、Debug=true 时开放。
func TestSysRouterPostOnlyAndAllowGetAndDebugIndex(t *testing.T) {
	prevDebug := core.GConfig.Debug
	// WithPnContext 需要从 GConfig.DB 取出 db1 连接池；注入占位池并在结束时清理，不触发真实连库
	core.GConfig.DB.RegisterPG("db1", &pgxpool.Pool{})
	t.Cleanup(func() {
		core.GConfig.Debug = prevDebug
		core.GConfig.DB.UnregisterPG("db1")
	})

	cfg := core.NewSysConfig()
	RegisterPublicController(cfg, "web", "/demo/sample", &testSampleCont{}).AllowGet("getinfo")
	RegisterPublicController(cfg, "web", "/demo/postonly", &testSampleCont{})

	// 1. 生产默认 Debug=false
	core.GConfig.Debug = false
	app := fiber.New()
	r := &SysRouter{Item: &router.RouterItem{Name: "web", Prefix: "/web"}}
	r.Setup(app, cfg.GetPagePool("web"))

	// POST 均正常放行
	reqPost, _ := http.NewRequest(http.MethodPost, "/web/demo/sample/del", nil)
	respPost, err := app.Test(reqPost)
	if err != nil || respPost.StatusCode != fiber.StatusOK {
		t.Fatalf("POST /del 应返回 200，got status=%v err=%v", respPost.StatusCode, err)
	}

	// AllowGet 白名单内的 getinfo 允许 GET
	reqGetOK, _ := http.NewRequest(http.MethodGet, "/web/demo/sample/getinfo", nil)
	respGetOK, err := app.Test(reqGetOK)
	if err != nil || respGetOK.StatusCode != fiber.StatusOK {
		t.Fatalf("AllowGet 白名单内的 GET /getinfo 应返回 200，got status=%v err=%v", respGetOK.StatusCode, err)
	}

	// 未在 AllowGet 白名单中的 del 用 GET 调用必须返回 405 且带 Allow: POST 头
	reqGetDenied, _ := http.NewRequest(http.MethodGet, "/web/demo/sample/del", nil)
	respGetDenied, err := app.Test(reqGetDenied)
	if err != nil || respGetDenied.StatusCode != fiber.StatusMethodNotAllowed {
		t.Fatalf("未声明 AllowGet 的 GET /del 应返回 405，got status=%v err=%v", respGetDenied.StatusCode, err)
	}
	if gotAllow := respGetDenied.Header.Get(fiber.HeaderAllow); gotAllow != fiber.MethodPost {
		t.Fatalf("405 响应应带 Allow: POST 头，实际为 %q", gotAllow)
	}

	// 纯 POST 控制器被 GET 调用必须返回 405 且带 Allow: POST 头
	reqPostOnlyGet, _ := http.NewRequest(http.MethodGet, "/web/demo/postonly/del", nil)
	respPostOnlyGet, err := app.Test(reqPostOnlyGet)
	if err != nil || respPostOnlyGet.StatusCode != fiber.StatusMethodNotAllowed {
		t.Fatalf("纯 POST 页面被 GET 调用应返回 405，got status=%v err=%v", respPostOnlyGet.StatusCode, err)
	}
	if gotAllow := respPostOnlyGet.Header.Get(fiber.HeaderAllow); gotAllow != fiber.MethodPost {
		t.Fatalf("纯 POST 405 响应应带 Allow: POST 头，实际为 %q", gotAllow)
	}

	// Debug=false 时，GET /web/ 不应暴露全量路由清单
	reqIdxProd, _ := http.NewRequest(http.MethodGet, "/web/", nil)
	respIdxProd, err := app.Test(reqIdxProd)
	if err != nil || respIdxProd.StatusCode == fiber.StatusOK {
		t.Fatalf("Debug=false 时 GET /web/ 不应返回 200 暴露路由清单，got status=%v err=%v", respIdxProd.StatusCode, err)
	}

	// 2. Debug=true 时，GET /web/ 恢复路由清单响应
	core.GConfig.Debug = true
	appDev := fiber.New()
	r.Setup(appDev, cfg.GetPagePool("web"))
	reqIdxDev, _ := http.NewRequest(http.MethodGet, "/web/", nil)
	respIdxDev, err := appDev.Test(reqIdxDev)
	if err != nil || respIdxDev.StatusCode != fiber.StatusOK {
		t.Fatalf("Debug=true 时 GET /web/ 应返回 200，got status=%v err=%v", respIdxDev.StatusCode, err)
	}
}

// TestWithPermPrefixResolvesCollisionAndMetadata 验证自定义 PermPrefix 解决同末段碰撞，以及 LoginOnly / AuditActs / RegisteredPages 能力。
func TestWithPermPrefixResolvesCollisionAndMetadata(t *testing.T) {
	cfg := core.NewSysConfig()
	p1 := RegisterController(cfg, "web", "/modA/item", &testSampleCont{}).
		LoginOnly("getinfo").
		AuditActs("del")
	p2 := RegisterController(cfg, "web", "/modB/item", &testSampleCont{},
		WithPermPrefix("m_modb_item"),
		WithMenuClass(1),
		WithMeta("业务模块", "明细页"),
	)

	if p1.PermKey("del") != "m_item:del" || p1.PermKey("DEL") != "m_item:DEL" ||
		!p1.IsLoginOnly("getinfo") || p1.IsLoginOnly("GETINFO") || p1.IsLoginOnly("del") || !p1.IsAuditAct("del") {
		t.Fatalf("p1 元数据不符合预期: prefix=%s", p1.EffectivePermPrefix())
	}
	if p2.PermKey("del") != "m_modb_item:del" || p2.MenuClass != 1 || p2.Title != "明细页" {
		t.Fatalf("p2 元数据不符合预期: prefix=%s class=%d title=%s", p2.EffectivePermPrefix(), p2.MenuClass, p2.Title)
	}

	pages := RegisteredPages(cfg, "web")
	if len(pages) != 2 || pages[0].Path != "/moda/item" || pages[1].Path != "/modb/item" {
		t.Fatalf("RegisteredPages 排序结果不符合预期: %+v", pages)
	}
}
