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

// permIndexKey 是挂在 core.App.SysExtension 上的路由权限前缀防碰撞索引键，
// 避免包级全局 map 长期持有短生命周期测试 App 引用导致内存泄漏。
const permIndexExtKey = "pnwind.routers.perm_index"

type permIndexStore struct {
	mu     sync.Mutex
	byPool map[string]map[string]string
}

func appPermIndex(conf *core.SysConfig) *permIndexStore {
	if conf == nil {
		conf = core.GConfig
	}
	if existing, ok := core.GetExt[*permIndexStore](conf, permIndexExtKey); ok && existing != nil {
		return existing
	}
	fresh := &permIndexStore{byPool: make(map[string]map[string]string)}
	if conf.SysExtension != nil {
		if prev, loaded := conf.SysExtension.LoadOrStore(permIndexExtKey, fresh); loaded {
			if s, ok := prev.(*permIndexStore); ok && s != nil {
				return s
			}
		}
	}
	return fresh
}

// RegisterOption 是注册控制器时的可选声明项。
type RegisterOption func(*Page)

// WithPermPrefix 自定义页面权限键前缀（例如 "m_orders_item"），用于解决不同业务路径末段同名碰撞问题。
// 不传时默认沿用 "m_" + path.Base(pagePath)。
func WithPermPrefix(prefix string) RegisterOption {
	return func(p *Page) {
		prefix = strings.ToLower(strings.TrimSpace(prefix))
		if prefix != "" {
			p.permPrefix = prefix
		}
	}
}

// WithMenuClass 显式指定页面所属菜单分组（0 管理菜单，1 用户菜单）。
func WithMenuClass(menuClass int16) RegisterOption {
	return func(p *Page) {
		p.MenuClass = menuClass
	}
}

// WithMeta 显式设置页面在菜单同步中的分组名称与页面标题。
func WithMeta(parentTitle, title string) RegisterOption {
	return func(p *Page) {
		p.ParentTitle = strings.TrimSpace(parentTitle)
		p.Title = strings.TrimSpace(title)
	}
}

// RegisterController 注册控制器：把控制器 pageObj 扫描成页面（见 page.go），登记到名字是 poolName 的页面池
// （"web"、"api" 等，和 LoadRouters / LoadRuters 里的 name 对应），页面路径是 pagePath。
// 返回 *Page 便于链式声明 AllowGet / LoginOnly / AuditActs / MenuMeta。
// 控制器写得不对、同一路径重复注册、或不同路径的生效权限前缀碰撞，都直接终止启动。
func RegisterController[T any](Conf *core.SysConfig, poolName string, pagePath string, pageObj *T, opts ...RegisterOption) *Page {
	return registerPage(Conf, poolName, pagePath, pageObj, false, opts...)
}

// RegisterPublicController 注册一个不用登录的页面，例如登录页：它所在的路由组要登录时，这个页面也不挂鉴权。其余和 RegisterController 一样。
func RegisterPublicController[T any](Conf *core.SysConfig, poolName string, pagePath string, pageObj *T, opts ...RegisterOption) *Page {
	return registerPage(Conf, poolName, pagePath, pageObj, true, opts...)
}

func registerPage[T any](Conf *core.SysConfig, poolName string, pagePath string, pageObj *T, public bool, opts ...RegisterOption) *Page {
	page, err := NewPage(pageObj)
	if err != nil {
		log.Panicf("RegisterController: %s %v，启动终止", pagePath, err)
	}
	normPath := strings.ToLower(path.Clean("/" + strings.TrimSpace(pagePath)))
	page.Public = public
	page.PoolName = poolName
	page.Path = normPath
	if strings.HasPrefix(normPath, "/sysuser/") {
		page.MenuClass = 1
	}
	for _, opt := range opts {
		if opt != nil {
			opt(page)
		}
	}

	permKey := page.EffectivePermPrefix()

	// 仅对需要鉴权的页面检查同一路由组内的权限前缀碰撞（防止权限键 <prefix>:<act> 混淆）
	if !public {
		store := appPermIndex(Conf)
		store.mu.Lock()
		idx := store.byPool[poolName]
		if idx == nil {
			idx = make(map[string]string)
			store.byPool[poolName] = idx
		}
		if existing, exists := idx[permKey]; exists && existing != normPath {
			store.mu.Unlock()
			log.Panicf("RegisterController: 路由组 %s 内页面权限前缀 %q 碰撞（已注册 %s，新注册 %s），请通过 routers.WithPermPrefix 指定独立前缀，启动终止", poolName, permKey, existing, normPath)
		}
		idx[permKey] = normPath
		store.mu.Unlock()
	}

	if loaded := Conf.GetPagePool(poolName).Store(normPath, page); loaded {
		log.Panicf("RegisterController: %s 重复注册，启动终止", pagePath)
	}
	return page
}

// RegisteredPages 返回指定应用容器与路由池中全部已注册页面，按 Path 字典序排列，供菜单权限自动扫描与文档导出使用。
func RegisteredPages(app *core.App, poolName string) []*Page {
	if app == nil {
		app = core.GConfig
	}
	if app == nil || app.PagePool == nil {
		return nil
	}
	pool, ok := app.PagePool.Load(poolName)
	if !ok || pool == nil {
		return nil
	}
	out := make([]*Page, 0, pool.Size())
	pool.Range(func(_ string, val any) bool {
		if p, ok := val.(*Page); ok && p != nil {
			out = append(out, p)
		}
		return true
	})
	slices.SortFunc(out, func(a, b *Page) int {
		return strings.Compare(a.Path, b.Path)
	})
	return out
}

type SysRouter struct {
	Item *router.RouterItem
	Auth fiber.Handler // 这一组页面的鉴权中间件，挂在每个页面的路由上；nil 表示这一组不鉴权
	App  *core.App     // 关联的应用容器，nil 时回退使用 core.GConfig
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
	ownerApp := r.App
	if ownerApp == nil {
		ownerApp = core.GConfig
	}
	// 每个页面一行：地址和它的 act。装完路由后按地址排好打印，调试模式下入口页也回这一份；
	// 用 make 建：没有页面时入口页回的是 []，不是 null
	pages := make([]string, 0, pool.Size())
	pool.Range(func(key string, value any) bool {
		// 按照页面路径安装路由：地址是 <页面路径>/<act>，例如 /sysmgr/sysset/sysadmin/list；act 可以不带。
		// 默认仅接受 POST，防止 GET 请求触发写操作或被恶意链接/预取误触；仅对显式 AllowGet 的只读 act 额外开放 GET。
		page := value.(*Page) // 页面池里的都是 RegisterController 放进来的 *Page
		metaGuard := func(ctx fiber.Ctx) error {
			setPageCtx(ctx, page)
			return ctx.Next()
		}
		handler := func(ctx fiber.Ctx) error {
			pnCtx, err := pncontext.WithPnContextForApp(ctx, ownerApp)
			if err != nil {
				log.Errorln(err)
				return err
			}
			return page.Dispatch(pnCtx)
		}
		if r.Auth != nil && !page.Public { // 这一组要登录，而且这个页面没有注册成不用登录的
			group.Post(key+"/:act?", metaGuard, r.Auth, handler)
		} else {
			group.Post(key+"/:act?", metaGuard, handler)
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
			group.Get(key+"/:act?", getGuard, metaGuard, r.Auth, handler)
		} else {
			group.Get(key+"/:act?", getGuard, metaGuard, handler)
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
	if r.Item.Prefix != "" && ownerApp != nil && ownerApp.Debug {
		group.Get("/", func(c fiber.Ctx) error {
			return c.JSON(pages)
		})
	}
}
