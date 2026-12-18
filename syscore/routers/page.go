package routers

import (
	"fmt"
	"maps"
	"path"
	"reflect"
	"slices"
	"strings"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"

	"github.com/gofiber/fiber/v3"
)

// ActFunc 一个操作的处理函数：控制器上的 Page_<act> 方法和 PageMain 方法都是这个写法。
type ActFunc = func(pnctx *pncontext.PnContext) error

// pageCtxKey 用于在 fiber.Ctx.Locals 中传递当前命中的 *Page 元数据给鉴权中间件。
type pageCtxKey struct{}

// PageFromCtx 读取当前请求命中的页面元数据；若非经 SysRouter 路由进入则返回 nil。
func PageFromCtx(ctx fiber.Ctx) *Page {
	if ctx == nil {
		return nil
	}
	p, _ := ctx.Locals(pageCtxKey{}).(*Page)
	return p
}

func setPageCtx(ctx fiber.Ctx, page *Page) {
	if ctx != nil && page != nil {
		ctx.Locals(pageCtxKey{}, page)
	}
}

// Page 一个页面，对应一个控制器。请求交给控制器有两种方式：
//
//	自动分发：控制器上每个 Page_<act> 方法是一个操作，按地址里的 act 调用。管理页面都这样写。
//	显式调用：控制器自己写了入口 PageMain，这个页面的请求全部交给它。不按 act 分的接口这样写。
//
// 控制器只在注册时扫描一次；请求到来时查表、直接调用方法，不经过反射。
type Page struct {
	Public        bool               // 不用登录就能访问，例如登录页（见 RegisterPublicController）
	PoolName      string             // 所属路由池名（如 "web"、"api"）
	Path          string             // 规范化后的页面路径（小写，如 /sysmgr/sysset/sysdept）
	GetActs       map[string]bool    // 显式允许使用 HTTP GET 调用的只读 act 集合（小写），其余 act 仅接受 POST
	LoginOnlyActs map[string]bool    // 仅要求已登录、免查 db_sys_menus 按钮行的 act 集合（如 getmainmenu、getsysconfig）
	AuditActsMap  map[string]bool    // 建议记录操作日志（loged=true）的 act 集合，供菜单同步时自动设置默认值
	MenuClass     int16              // 所属菜单分组：0 管理菜单，1 用户菜单
	ParentTitle   string             // 上级菜单展示名（可选，来自 ControllerBase.CntlrParentName 或 MenuMeta）
	Title         string             // 页面展示名（可选，来自 ControllerBase.CntlrName 或 MenuMeta）
	permPrefix    string             // 权限键前缀（默认 "m_" + path.Base(Path)），可通过 WithPermPrefix / PermPrefix 自定义
	main          ActFunc            // 控制器的 PageMain，没写就是 nil
	acts          map[string]ActFunc // act → Page_<act> 方法
}

// AllowGet 显式声明允许 HTTP GET 请求的只读 act（例如 getmainmenu、getsysconfig）。
// 其余所有 act 仅响应 POST，彻底阻止浏览器/爬虫通过 GET 触发写操作。
func (p *Page) AllowGet(acts ...string) *Page {
	if p.GetActs == nil {
		p.GetActs = make(map[string]bool, len(acts))
	}
	for _, a := range acts {
		a = strings.ToLower(strings.TrimSpace(a))
		if a != "" {
			p.GetActs[a] = true
		}
	}
	return p
}

// LoginOnly 声明仅需登录、免逐按钮查 db_sys_menus 的 act（例如 getmainmenu、getsysconfig）。
// 替代鉴权中间件中对固定路径后缀的硬编码豁免。
func (p *Page) LoginOnly(acts ...string) *Page {
	if p.LoginOnlyActs == nil {
		p.LoginOnlyActs = make(map[string]bool, len(acts))
	}
	for _, a := range acts {
		a = strings.ToLower(strings.TrimSpace(a))
		if a != "" {
			p.LoginOnlyActs[a] = true
		}
	}
	return p
}

// AuditActs 声明默认应记操作日志（loged=true）的 act，供菜单权限自动同步使用。
func (p *Page) AuditActs(acts ...string) *Page {
	if p.AuditActsMap == nil {
		p.AuditActsMap = make(map[string]bool, len(acts))
	}
	for _, a := range acts {
		a = strings.ToLower(strings.TrimSpace(a))
		if a != "" {
			p.AuditActsMap[a] = true
		}
	}
	return p
}

// MenuMeta 设置页面在菜单同步中的分组与显示名称元数据。
func (p *Page) MenuMeta(menuClass int16, parentTitle, title string) *Page {
	p.MenuClass = menuClass
	if parentTitle != "" {
		p.ParentTitle = parentTitle
	}
	if title != "" {
		p.Title = title
	}
	return p
}

// EffectivePermPrefix 返回页面生效的权限键前缀（默认 "m_" + path.Base(Path)）。
func (p *Page) EffectivePermPrefix() string {
	if p.permPrefix != "" {
		return p.permPrefix
	}
	return "m_" + path.Base(p.Path)
}

// PermKey 返回某个 act 对应的完整权限键（形如 m_sysdept:add）。
// 保留请求中 act 的原始大小写，与 Page.Dispatch 及 AllowGet 精确匹配口径一致：
// 防止大写 act（如 /LIST）被误转小写通过鉴权与记审计后再落到分发层报 -99999。
func (p *Page) PermKey(act string) string {
	return p.EffectivePermPrefix() + ":" + act
}

// IsLoginOnly 判断指定 act 是否声明为仅需登录免按钮鉴权（精确匹配小写，与 Page.Dispatch 口径一致）。
func (p *Page) IsLoginOnly(act string) bool {
	if len(p.LoginOnlyActs) == 0 {
		return false
	}
	return p.LoginOnlyActs[act]
}

// IsAuditAct 判断指定 act 在同步菜单时默认是否记录操作日志。
// 若页面显式调用了 AuditActs，以显式集合为准；否则默认对写操作（add/edit/del/clear/switch/reset*/save*）开启审计。
func (p *Page) IsAuditAct(act string) bool {
	a := strings.ToLower(strings.TrimSpace(act))
	if len(p.AuditActsMap) > 0 {
		return p.AuditActsMap[a]
	}
	switch a {
	case "add", "edit", "del", "clear", "switch", "resetpwd", "resettotp", "rolesave", "menusetsave", "password", "setavatar":
		return true
	}
	return strings.HasPrefix(a, "set") || strings.HasPrefix(a, "save") || strings.HasPrefix(a, "reset") || strings.HasPrefix(a, "del")
}

// Acts 返回该页面全部按字母排序的 act 名称列表；PageMain 页面返回 nil。
func (p *Page) Acts() []string {
	if p.main != nil || len(p.acts) == 0 {
		return nil
	}
	return slices.Sorted(maps.Keys(p.acts))
}

// HasPageMain 返回该页面是否为自定义 PageMain 入口。
func (p *Page) HasPageMain() bool {
	return p.main != nil
}

// NewPage 扫描控制器 ctrl 上的方法：PageMain 是入口；Page_list 这样的是 act "list"（去掉 Page_ 再转成小写）。
func NewPage[T any](ctrl *T) (*Page, error) {
	page := &Page{acts: map[string]ActFunc{}}
	t := reflect.TypeOf(ctrl)
	for i := range t.NumMethod() {
		m := t.Method(i)
		if m.Name != "PageMain" && !strings.HasPrefix(m.Name, "Page_") {
			continue
		}
		// m.Func 就是这个方法本身（接收者是第一个参数），取出来之后调用它是普通的函数调用
		fn, isOk := m.Func.Interface().(func(*T, *pncontext.PnContext) error)
		if !isOk {
			return nil, fmt.Errorf("%s.%s 的写法不对，要写成 func (c *XxxCont) %s(pnctx *pncontext.PnContext) error", t, m.Name, m.Name)
		}
		act := func(pnctx *pncontext.PnContext) error { return fn(ctrl, pnctx) }
		if m.Name == "PageMain" {
			page.main = act
			continue
		}
		name := strings.ToLower(strings.TrimPrefix(m.Name, "Page_"))
		if _, exists := page.acts[name]; exists {
			return nil, fmt.Errorf("%s 上有两个方法都对应 act %q，方法名转成小写后不能相同", t, name)
		}
		page.acts[name] = act
	}
	if page.main == nil && len(page.acts) == 0 {
		return nil, fmt.Errorf("%s 上没有 Page_ 开头的方法，也没有 PageMain", t)
	}
	// 自动提取内嵌 ControllerBase 的展示名称，便于菜单扫描同步
	if v := reflect.ValueOf(ctrl); v.Kind() == reflect.Pointer && !v.IsNil() {
		elem := v.Elem()
		if elem.Kind() == reflect.Struct {
			if f := elem.FieldByName("CntlrParentName"); f.IsValid() && f.Kind() == reflect.String {
				page.ParentTitle = strings.TrimSpace(f.String())
			}
			if f := elem.FieldByName("CntlrName"); f.IsValid() && f.Kind() == reflect.String {
				page.Title = strings.TrimSpace(f.String())
			}
		}
	}
	return page, nil
}

// Dispatch 把请求交给控制器：有 PageMain 就交给它，没有就按 pnctx.Act 调用对应的 Page_ 方法。
func (p *Page) Dispatch(pnctx *pncontext.PnContext) error {
	if p.main != nil {
		return p.main(pnctx)
	}
	if fn, isOk := p.acts[pnctx.Act]; isOk {
		return fn(pnctx)
	}
	return pnctx.RespErr(utils.Resp_code_OptFail99999, "unknown act: "+pnctx.Act)
}

// String 这个页面的入口，启动时打印用：显式调用是 PageMain，自动分发是全部 act（按字母顺序）；不用登录的页面带上标记。
func (p *Page) String() string {
	s := "PageMain"
	if p.main == nil {
		s = strings.Join(slices.Sorted(maps.Keys(p.acts)), " ")
	}
	if p.Public {
		s += "（不用登录）"
	}
	return s
}
