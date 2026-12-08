package routers

import (
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/pnlibs"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/core/router"

	"github.com/gofiber/fiber/v3"
)

// basePathRegistry 按 (SysConfig 实例, 路由组名) 记录需鉴权页面的末段名（path.Base）到完整路径的映射。
// 鉴权权限键格式为 m_<页面末段>:<act>，启动期拦截同一路由组内同名末段碰撞，杜绝跨模块权限键混淆，
// 同时不干扰公开页面（如登录页）及彼此独立的路由组（如 web 与 api）。
type baseRegistryKey struct {
	conf     *core.SysConfig
	poolName string
}

var (
	basePathMu       sync.Mutex
	basePathRegistry = make(map[baseRegistryKey]map[string]string)
)

// RegisterController 注册控制器：把控制器 pageObj 扫描成页面（见 page.go），登记到名字是 poolName 的页面池
// （"web"、"api" 等，和 LoadRuters 里的 name 对应），页面路径是 pagePath。
// 返回 *Page 便于链式声明显式允许 GET 的只读 act（如 .AllowGet("getmainmenu")）。
// 控制器写得不对、同一路径重复注册、或不同路径的末段页面名碰撞，都直接终止启动。
func RegisterController[T any](Conf *core.SysConfig, poolName string, pagePath string, pageObj *T) *Page {
	return registerPage(Conf, poolName, pagePath, pageObj, false)
}

// RegisterPublicController 注册一个不用登录的页面，例如登录页：它所在的路由组要登录时，这个页面也不挂鉴权。其余和 RegisterController 一样。
func RegisterPublicController[T any](Conf *core.SysConfig, poolName string, pagePath string, pageObj *T) *Page {
	return registerPage(Conf, poolName, pagePath, pageObj, true)
}

func registerPage[T any](Conf *core.SysConfig, poolName string, pagePath string, pageObj *T, public bool) *Page {
	page, err := NewPage(pageObj)
	if err != nil {
		log.Panicf("RegisterController: %s %v，启动终止", pagePath, err)
	}
	page.Public = public

	normPath := strings.ToLower(path.Clean("/" + strings.TrimSpace(pagePath)))
	baseName := path.Base(normPath)

	// 仅对需要鉴权的页面检查同一路由组内的末段名碰撞（防止权限键 m_<base>:<act> 混淆）
	if !public {
		basePathMu.Lock()
		regKey := baseRegistryKey{conf: Conf, poolName: poolName}
		idx := basePathRegistry[regKey]
		if idx == nil {
			idx = make(map[string]string)
			basePathRegistry[regKey] = idx
		}
		if existing, exists := idx[baseName]; exists && existing != normPath {
			basePathMu.Unlock()
			log.Panicf("RegisterController: 路由组 %s 内页面末段名称 %q 碰撞（已注册 %s，新注册 %s），启动终止", poolName, baseName, existing, normPath)
		}
		idx[baseName] = normPath
		basePathMu.Unlock()
	}

	if loaded := Conf.GetPagePool(poolName).Store(normPath, page); loaded {
		log.Panicf("RegisterController: %s 重复注册，启动终止", pagePath)
	}
	return page
}

type SysRouter struct {
	Item *router.RouterItem
	Auth fiber.Handler // 这一组页面的鉴权中间件，挂在每个页面的路由上；nil 表示这一组不鉴权
}

func (r *SysRouter) GetItem() *router.RouterItem {
	return r.Item
}

func (r *SysRouter) Setup(app *fiber.App, pool *pnlibs.PnObjects[string, any]) {
	log.Printf("SysRouter.Setup: %s，前缀 [%s]，页面 %d 个", r.Item.Name, r.Item.Prefix, pool.Size())
	// 前缀为空时直接挂在 app 上，不使用 app.Group
	var group fiber.Router = app
	if r.Item.Prefix != "" {
		group = app.Group(r.Item.Prefix)
	}
	// 每个页面一行：地址和它的 act。装完路由后按地址排好打印，调试模式下入口页也回这一份；
	// 用 make 建：没有页面时入口页回的是 []，不是 null
	pages := make([]string, 0, pool.Size())
	pool.Range(func(key string, value any) bool {
		// 按照页面路径安装路由：地址是 <页面路径>/<act>，例如 /sysmgr/sysset/sysadmin/list；act 可以不带。
		// 默认仅接受 POST，防止 GET 请求触发写操作或被恶意链接/预取误触；仅对显式 AllowGet 的只读 act 额外开放 GET。
		page := value.(*Page) // 页面池里的都是 RegisterController 放进来的 *Page
		handler := func(ctx fiber.Ctx) error {
			pnCtx, err := pncontext.WithPnContext(ctx)
			if err != nil {
				log.Errorln(err)
				return err
			}
			return page.Dispatch(pnCtx)
		}
		if r.Auth != nil && !page.Public { // 这一组要登录，而且这个页面没有注册成不用登录的
			group.Post(key+"/:act?", r.Auth, handler)
		} else {
			group.Post(key+"/:act?", handler)
		}

		// 为每个页面显式挂载受限 GET 路由：
		// - 未声明 AllowGet 或 act 不在白名单时立即回 Allow: POST + 405，直接记入访问日志，不再落入 noAccessLog 与 ./public 静态磁盘探测；
		// - act 精确匹配小写（与 auth_jwt.go 口径一致）。
		getGuard := func(ctx fiber.Ctx) error {
			if len(page.GetActs) > 0 && page.GetActs[ctx.Params("act")] {
				return ctx.Next()
			}
			ctx.Set(fiber.HeaderAllow, fiber.MethodPost)
			return fiber.ErrMethodNotAllowed
		}
		if r.Auth != nil && !page.Public {
			group.Get(key+"/:act?", getGuard, r.Auth, handler)
		} else {
			group.Get(key+"/:act?", getGuard, handler)
		}

		pages = append(pages, r.Item.Prefix+key+": "+page.String())
		return true
	})
	slices.Sort(pages)
	for _, line := range pages {
		log.Println("  " + line)
	}

	// 入口页 GET <前缀>（例如 /web、/api）：回这一组注册的全部页面，就是上面打印的那几行。
	// 不挂鉴权：它只列地址和 act，访问页面本身照样要登录；仅在 Debug 调试模式且有前缀时挂（前缀为空时是网站 "/" 会挡住静态首页），生产环境默认关闭。
	if r.Item.Prefix != "" && core.GConfig != nil && core.GConfig.Debug {
		group.Get("/", func(c fiber.Ctx) error {
			return c.JSON(pages)
		})
	}
}
