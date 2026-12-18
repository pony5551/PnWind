package sysmgr

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/controller"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

type SysMenusCont struct {
	controller.ControllerBase
	SVC SysMenusService
}

// parseMenuParams 解析菜单通用查询参数（parentId / menuclass / menutag）
func (c *SysMenusCont) parseMenuParams(pnctx *pncontext.PnContext) (parentId int64, menuclass, menutag string, err error) {
	parentIdStr := pnctx.Query("parentId", "0")
	menuclass = pnctx.Query("menuclass", "")
	menutag = pnctx.Query("menutag", "")
	parentId, err = strconv.ParseInt(parentIdStr, 10, 64)
	return
}

// loadMenuData 从数据库一次性加载一个菜单分组的全部菜单（菜单为树形结构，全量加载后在内存中组装）；menuClass 见 IntoTempMenu
func (c *SysMenusCont) loadMenuData(pnctx *pncontext.PnContext, menuClass int16) (menusData []models.SysMenus, err error) {
	err = c.SVC.IntoTempMenu(pnctx, &menusData, menuClass)
	return
}

// listClass 菜单管理页、角色管理页要看哪个菜单分组：地址参数 menuclass，不带或 0 是管理菜单，1 是用户菜单，all 是两组都要
func listClass(pnctx *pncontext.PnContext) (int16, error) {
	switch pnctx.Query("menuclass", "0") {
	case "0":
		return models.MenuClassAdmin, nil
	case "1":
		return models.MenuClassUser, nil
	case "all":
		return -1, nil
	}
	return 0, pncontext.NewError(utils.Resp_code_paramParsel20002, "菜单分组只能是 0、1 或者 all")
}

// 获取主体菜单（用于前端路由渲染，含 meta 结构）：只给登录的人自己那个菜单分组里（管理员是管理菜单，用户是用户菜单）、
// 这个账号有权限的菜单和按钮，见 menuAllow。
// 仅当登录主体满足 token.IsSuperAdmin()（管理员通道且 user_id=superadmin）时，检查 must_change_pwd 并经 message 返回安全提示，
// 普通管理员与普通用户通道一律不查库且恒返回空串。
func (c *SysMenusCont) Page_getmainmenu(pnctx *pncontext.PnContext) error {
	token := models.TokenOf(pnctx.TokenList) // 兼容 *session.Principal 与 *models.SysTokenList
	if token == nil {
		return pnctx.RespOK([]SysMenusListItem{}, "")
	}
	menusData, err := c.loadMenuData(pnctx, token.MenuClass())
	if err != nil {
		return err
	}
	parentId, menuclass, menutag, err := c.parseMenuParams(pnctx)
	if err != nil {
		return err
	}
	menuRoot := &SysMenusListRoot{Data: []SysMenusListItem{}}
	c.SVC.ReadLevelMenuMemForMain(pnctx, menusData, menuRoot, parentId, menuclass, menutag, true, 0, menuAllow(pnctx))
	notice := ""
	if token.IsSuperAdmin() {
		notice = c.SVC.SuperAdminSecurityNotice(pnctx)
	}
	return pnctx.RespOK(menuRoot.Data, notice)
}

// menuAllow 主菜单按它过滤：这个账号的权限键（登录时由这个账号的各个角色的权限合起来，记在令牌表里）。
// 超级管理员回 nil，表示不过滤：和登录校验一样，不查个人权限。
func menuAllow(pnctx *pncontext.PnContext) map[string]bool {
	token := models.TokenOf(pnctx.TokenList) // 兼容 *session.Principal 与 *models.SysTokenList
	if token == nil {
		return map[string]bool{}
	}
	if token.IsSuperAdmin() {
		return nil
	}
	allow := make(map[string]bool, len(token.UserMenuSet))
	for _, key := range token.UserMenuSet {
		allow[key] = true
	}
	return allow
}

// 获取菜单列表（用于菜单管理页面，含完整字段）。地址参数 menuclass 选菜单分组，见 listClass
func (c *SysMenusCont) Page_menulist(pnctx *pncontext.PnContext) error {
	menuClass, err := listClass(pnctx)
	if err != nil {
		return err
	}
	menusData, err := c.loadMenuData(pnctx, menuClass)
	if err != nil {
		return err
	}
	parentId, menuclass, menutag, err := c.parseMenuParams(pnctx)
	if err != nil {
		return err
	}
	menuRoot := &SysMenusListRoot{Data: []SysMenusListItem{}}
	c.SVC.ReadLevelMenuMem(pnctx, menusData, menuRoot, parentId, menuclass, menutag, true)
	return pnctx.RespOK(menuRoot.Data, "")
}

// Page_list 默认列表（同 Page_menulist）
func (c *SysMenusCont) Page_list(pnctx *pncontext.PnContext) error {
	return c.Page_menulist(pnctx)
}

// 新增菜单
func (c *SysMenusCont) Page_add(pnctx *pncontext.PnContext) error {
	var dataForm models.MenusForm
	if err := pnctx.Bind(&dataForm); err != nil {
		return err
	}
	dataForm.CreatedAt = time.Now()
	dataForm.UpdatedAt = time.Now()
	if err := fixAuths(&dataForm); err != nil {
		return err
	}
	if err := c.SVC.Insert(pnctx, &dataForm); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "新增成功.")
}

// fixAuths 整理表单里的权限标识 auths，新增、修改都先过它：
// 没传、传的是 JSON 的 null，都存成 JSON 的空串 ""（和前端不填时传的一样）：这一列存了 NULL，
// 读菜单时那一行读不出来，所有人的菜单就都取不到了；
// 按钮（MenuType 3）的 auths 必须是合法 JSON 字符串，严格反序列化校验后赋给 name，拒绝数组/对象乱入。
func fixAuths(dataForm *models.MenusForm) error {
	if len(dataForm.Auths) == 0 || string(dataForm.Auths) == "null" {
		dataForm.Auths = []byte(`""`)
	}
	if dataForm.MenuType == models.MenuTypeButton {
		var authStr string
		if err := json.Unmarshal(dataForm.Auths, &authStr); err != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "按钮权限标识必须为合法字符串")
		}
		dataForm.Name = strings.TrimSpace(authStr)
		if dataForm.Name == "" {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "权限标识不能为空")
		}
		// 规范化回写为标准 JSON 字符串，防止残留空白或非法转义
		if encoded, err := json.Marshal(dataForm.Name); err == nil {
			dataForm.Auths = encoded
		}
	}
	return nil
}

// 修改菜单（只改已有的，不会新增）
func (c *SysMenusCont) Page_edit(pnctx *pncontext.PnContext) error {
	var dataForm models.MenusForm
	if err := pnctx.Bind(&dataForm); err != nil {
		return err
	}
	if dataForm.Id <= 0 {
		return pnctx.RespErr(utils.Resp_code_paramParsel20002, "id不能为空")
	}
	dataForm.CreatedAt = time.Now()
	dataForm.UpdatedAt = time.Now()
	if err := fixAuths(&dataForm); err != nil {
		return err
	}
	if err := c.SVC.Update(pnctx, &dataForm); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "修改菜单成功.")
}

// 删除菜单（使用强类型 DataIdsForm，支持批量删除；OpenDataDelete=false 时仅 superadmin 放行）
func (c *SysMenusCont) Page_del(pnctx *pncontext.PnContext) error {
	if !core.GConfig.OpenDataDelete && !utils.IsSuperAdmin(pnctx) {
		return utils.RespDeleteDisabled(pnctx)
	}
	var dataForm models.DataIdsForm
	if err := pnctx.Bind(&dataForm); err != nil {
		return err
	}
	if err := c.SVC.Delete(pnctx, dataForm.Ids); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "删除菜单成功.")
}

// Page_syncpreview 扫描后端已注册路由与 db_sys_menus 的差异（仅限超级管理员）
func (c *SysMenusCont) Page_syncpreview(pnctx *pncontext.PnContext) error {
	if !utils.IsSuperAdmin(pnctx) {
		return pnctx.RespErr(utils.Resp_code_authFail30002, "无权操作，仅限超级管理员")
	}
	poolName := strings.TrimSpace(pnctx.Query("pool", "web"))
	res, err := c.SVC.SyncPreview(pnctx, poolName)
	if err != nil {
		return err
	}
	return pnctx.RespOK(res, "")
}

// Page_syncapply 按后端注册路由一键幂等补齐缺失的按钮权限行（仅限超级管理员，不覆盖人工修改项）
func (c *SysMenusCont) Page_syncapply(pnctx *pncontext.PnContext) error {
	if !utils.IsSuperAdmin(pnctx) {
		return pnctx.RespErr(utils.Resp_code_authFail30002, "无权操作，仅限超级管理员")
	}
	poolName := strings.TrimSpace(pnctx.Query("pool", "web"))
	res, err := c.SVC.SyncApply(pnctx, poolName)
	if err != nil {
		return err
	}
	return pnctx.RespOK(res, "菜单按钮权限同步完成")
}
