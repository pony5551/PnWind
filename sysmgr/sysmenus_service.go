package sysmgr

import (
	"context"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

const superAdminDefaultPwdNotice = "安全警告：超级管理员仍在使用初始默认密码，请尽快修改密码！"

type SysMenusService struct {
	pageservice.PageService
}

// SuperAdminSecurityNotice 检测超级管理员是否仍须修改初始默认密码（db_sys_admin.must_change_pwd）。
// 仅在调用方已确认当前登录主体为管理员通道的 superadmin 后调用；
// 除 sql.ErrNoRows 外的数据库异常仅记告警日志并返回空串，确保主菜单接口永不因安全提示查询而失败。
func (c *SysMenusService) SuperAdminSecurityNotice(pnctx *pncontext.PnContext) string {
	if pnctx == nil || pnctx.DB == nil {
		return ""
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	mustChangePwd, err := database.GetScalar[bool](ctx, pnctx.DB,
		"SELECT must_change_pwd FROM db_sys_admin WHERE user_id=$1 AND deleted_at IS NULL LIMIT 1",
		utils.SuperAdminUserID)
	if err != nil {
		if !database.IsNoRows(err) {
			log.Warnln("查询超级管理员初始密码安全状态失败:", err)
		}
		return ""
	}
	if mustChangePwd {
		return superAdminDefaultPwdNotice
	}
	return ""
}

type SysMenusListRoot struct {
	Data []SysMenusListItem
}

type SysMenusListItem map[string]interface{}
type SysMenusListItemMate map[string]interface{}

// IntoTempMenu 从数据库加载一个菜单分组的全部菜单（按 parent_id / rank 排序，便于后续树组装）。
// menuClass 是菜单分组（models.MenuClassAdmin、MenuClassUser）；负数是两组都要（角色管理页配权限用）。
// 携带请求上下文超时并附带 LIMIT 10000 兜底，防止慢查询或异常大表 OOM。
func (c *SysMenusService) IntoTempMenu(pnctx *pncontext.PnContext, menusData *[]models.SysMenus, menuClass int16) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	strSQL := `SELECT id, menu_class, menu_type, parent_id, title, name, path, component, rank, redirect,
		icon, extra_icon, enter_transition, leave_transition, active_path, auths, frame_src,
		frame_loading, keep_alive, hidden_tag, fixed_tag, show_link, show_parent, loged, created_at, updated_at
		FROM db_sys_menus WHERE ($1 < 0 OR menu_class = $1) ORDER BY parent_id ASC, rank ASC LIMIT 10000`
	rows, err := database.Select[models.SysMenus](ctx, pnctx.DB, strSQL, menuClass)
	if err != nil {
		return err
	}
	*menusData = rows
	return nil
}

// buildMenuParentIndex 按 parent_id 建立 O(N) 邻接索引，保留 menusData 原有的 rank 顺序。
func buildMenuParentIndex(menusData []models.SysMenus) map[int64][]models.SysMenus {
	byParent := make(map[int64][]models.SysMenus, len(menusData))
	for _, m := range menusData {
		byParent[m.ParentId] = append(byParent[m.ParentId], m)
	}
	return byParent
}

// ReadLevelMenuMem 递归组装菜单树（用于菜单管理列表）。
// 内部先按 parent_id 建索引将复杂度降至 O(N)，并强制检查 visited 环路集合与 utils.MaxTreeDepth 深度上限，
// 即使数据库中存在环路或超深数据也不会栈溢出。
func (c *SysMenusService) ReadLevelMenuMem(_ *pncontext.PnContext, menusData []models.SysMenus, JsonItem interface{}, ParentId int64, _ string, _ string, Isfirst bool) {
	if len(menusData) == 0 || JsonItem == nil {
		return
	}
	byParent := buildMenuParentIndex(menusData)
	visited := make(map[int64]bool, len(menusData))
	if ParentId > 0 {
		visited[ParentId] = true
	}
	nodes := c.buildMenuNodes(byParent, ParentId, 0, Isfirst, visited)
	if Isfirst {
		if root, ok := JsonItem.(*SysMenusListRoot); ok && root != nil {
			root.Data = append(root.Data, nodes...)
		}
		return
	}
	if item, ok := JsonItem.(*SysMenusListItem); ok && item != nil {
		children, _ := (*item)["children"].([]interface{})
		for _, n := range nodes {
			children = append(children, n)
		}
		(*item)["children"] = children
	}
}

func (c *SysMenusService) buildMenuNodes(byParent map[int64][]models.SysMenus, parentID int64, depth int, isFirst bool, visited map[int64]bool) []SysMenusListItem {
	if depth >= utils.MaxTreeDepth {
		log.Warnf("菜单树层级超过上限 %d，截断子树 parent_id=%d", utils.MaxTreeDepth, parentID)
		return nil
	}
	childrenRows := byParent[parentID]
	if len(childrenRows) == 0 {
		return nil
	}
	result := make([]SysMenusListItem, 0, len(childrenRows))
	for _, v := range childrenRows {
		if visited[v.Id] {
			log.Warnf("检测到菜单树环路或重复节点，已跳过 id=%d parent_id=%d", v.Id, v.ParentId)
			continue
		}
		visited[v.Id] = true

		mn := SysMenusListItem{}
		mn["key"] = v.Name
		utils.DbStructToMap(mn, &v, "json")

		if isFirst {
			mn["component"] = ""
		} else {
			mn["component"] = v.Component
		}
		mn["power_count"] = 0

		subNodes := c.buildMenuNodes(byParent, v.Id, depth+1, false, visited)
		if len(subNodes) > 0 {
			subList := make([]interface{}, len(subNodes))
			for i, sub := range subNodes {
				subList[i] = sub
			}
			mn["children"] = subList
			mn["power_count"] = len(subList)
		}
		result = append(result, mn)
	}
	return result
}

// ReadLevelMenuAuths 读取某节点的直接子权限标识列表（auths）。
// allow 不是 nil 时只留账号有权限的：按这一行的 name 查，按钮行的 name 就是权限键
func (c *SysMenusService) ReadLevelMenuAuths(_ *pncontext.PnContext, menusData []models.SysMenus, ParentId int64, allow map[string]bool) []string {
	AuthsList := []string{}
	for _, v := range menusData {
		if v.ParentId == ParentId {
			Auths := strings.ReplaceAll(string(v.Auths), `"`, ``)
			if Auths != "" && (allow == nil || allow[v.Name]) {
				AuthsList = append(AuthsList, Auths)
			}
		}
	}
	return AuthsList
}

func collectChildAuths(children []models.SysMenus, allow map[string]bool) []string {
	authsList := []string{}
	for _, v := range children {
		auths := strings.ReplaceAll(string(v.Auths), `"`, ``)
		if auths != "" && (allow == nil || allow[v.Name]) {
			authsList = append(authsList, auths)
		}
	}
	return authsList
}

// ReadLevelMenuMemForMain 递归组装前端路由菜单（仅包含 type 0/1/2/4 的菜单项，含完整 meta 结构）。
// parentRank 为父节点的 effectiveRank（顶层传 0），子节点 effectiveRank = parentRank+10000 + v.Rank，
// 保证扁平化排序后父节点始终在子节点前面，面包屑 getParentPaths DFS 能正确识别层级。
// allow 是账号的权限键，按它过滤；nil 表示不过滤（超级管理员）。
// 内部使用 O(N) 父子索引 + visited 环路集合 + utils.MaxTreeDepth 深度上限，防止环路或深树触发栈溢出。
func (c *SysMenusService) ReadLevelMenuMemForMain(_ *pncontext.PnContext, menusData []models.SysMenus, JsonItem interface{}, ParentId int64, _ string, _ string, Isfirst bool, parentRank int64, allow map[string]bool) {
	if len(menusData) == 0 || JsonItem == nil {
		return
	}
	byParent := buildMenuParentIndex(menusData)
	visited := make(map[int64]bool, len(menusData))
	if ParentId > 0 {
		visited[ParentId] = true
	}
	nodes := c.buildMainMenuNodes(byParent, ParentId, 0, Isfirst, parentRank, allow, visited)
	if Isfirst {
		if root, ok := JsonItem.(*SysMenusListRoot); ok && root != nil {
			root.Data = append(root.Data, nodes...)
		}
		return
	}
	if item, ok := JsonItem.(*SysMenusListItem); ok && item != nil {
		children, _ := (*item)["children"].([]interface{})
		for _, n := range nodes {
			children = append(children, n)
		}
		(*item)["children"] = children
	}
}

func (c *SysMenusService) buildMainMenuNodes(byParent map[int64][]models.SysMenus, parentID int64, depth int, isFirst bool, parentRank int64, allow map[string]bool, visited map[int64]bool) []SysMenusListItem {
	if depth >= utils.MaxTreeDepth {
		log.Warnf("主菜单树层级超过上限 %d，截断子树 parent_id=%d", utils.MaxTreeDepth, parentID)
		return nil
	}
	childrenRows := byParent[parentID]
	if len(childrenRows) == 0 {
		return nil
	}
	result := make([]SysMenusListItem, 0, len(childrenRows))
	for _, v := range childrenRows {
		if v.MenuType != models.MenuTypeMenu &&
			v.MenuType != models.MenuTypeIframe &&
			v.MenuType != models.MenuTypeLink &&
			v.MenuType != models.MenuTypeTab {
			continue
		}
		if visited[v.Id] {
			log.Warnf("检测到主菜单树环路或重复节点，已跳过 id=%d parent_id=%d", v.Id, v.ParentId)
			continue
		}
		visited[v.Id] = true

		mn := SysMenusListItem{}
		mn["key"] = v.Name
		if isFirst {
			mn["component"] = ""
		} else {
			mn["component"] = v.Component
		}
		mn["path"] = v.Path
		mn["name"] = v.Name
		mn["redirect"] = v.Redirect
		mn["power_count"] = 0

		// effectiveRank 保证子节点排序值 > 父节点排序值，避免扁平化后子节点排到父节点前面
		effectiveRank := parentRank + 10000 + int64(v.Rank)

		directChildren := byParent[v.Id]
		auths := collectChildAuths(directChildren, allow)

		// 前端的路由守卫拿它和登录接口回的 roles 比：管理菜单要 r_Admin，用户菜单要 r_Users（两个登录接口各带自己的那一个）
		menuRoles := []string{"r_Admin"}
		if v.MenuClass == models.MenuClassUser {
			menuRoles = []string{"r_Users"}
		}
		mnMeta := SysMenusListItemMate{
			"title":        v.Title,
			"menuType":     v.MenuType,
			"icon":         v.Icon,
			"extraIcon":    v.ExtraIcon,
			"showLink":     v.ShowLink,
			"showParent":   v.ShowParent,
			"roles":        menuRoles,
			"keepAlive":    v.KeepAlive,
			"frameSrc":     v.FrameSrc,
			"frameLoading": v.FrameLoading,
			"hiddenTag":    v.HiddenTag,
			"fixedTag":     v.FixedTag,
			"activePath":   v.ActivePath,
			"rank":         effectiveRank,
			"auths":        auths,
		}
		mn["meta"] = mnMeta

		subNodes := c.buildMainMenuNodes(byParent, v.Id, depth+1, false, effectiveRank, allow, visited)

		// 按权限过滤：
		//   - 若已有通过权限校验的下级页面/Tab（len(subNodes) > 0），父节点保留作为目录或 Tab 容器；
		//   - 若无下级通过，但节点本身拥有已授权的直接按钮权限（len(auths) > 0），保留页面自身（兼容「主页面 + 下挂 Tab 子页」混合结构）；
		//   - 若既无下级通过也无自身按钮权限：库中存在非按钮子节点（纯目录或纯 Tab 容器）时整项裁掉；叶子页仅在 allow[v.Name] 显式授权时保留。
		if allow != nil && len(subNodes) == 0 && len(auths) == 0 {
			isContainer := slices.ContainsFunc(directChildren, func(m models.SysMenus) bool {
				return m.MenuType != models.MenuTypeButton
			})
			if isContainer || !allow[v.Name] {
				continue
			}
		}
		if len(subNodes) > 0 {
			subList := make([]interface{}, len(subNodes))
			for i, sub := range subNodes {
				subList[i] = sub
			}
			mn["children"] = subList
			mn["power_count"] = len(subList)
		}
		result = append(result, mn)
	}
	return result
}

// fixClass 定下这一行在哪个菜单分组：有上级的跟上级走（表单里填的不算），顶级的用表单里的。
// 一棵菜单树要整个在一个分组里：登录校验按按钮行的分组认它是给管理员用的还是给用户用的（syscore/middleware 的 IsAuthenticated）。
// 上级不存在时留着表单里的值（和原来一样，不在这里拦）
func (c *SysMenusService) fixClass(ctx context.Context, q utils.TreeQuerier, dataForm *models.MenusForm) error {
	if dataForm.ParentId == 0 {
		return nil
	}
	class, err := database.GetScalar[int16](ctx, q, "select menu_class from db_sys_menus where id=$1", dataForm.ParentId)
	if database.IsNoRows(err) {
		return nil
	}
	if err != nil {
		return err
	}
	dataForm.MenuClass = class
	return nil
}

// validateTabMenu 校验 Tab菜单（MenuType=4）相关的父子结构约束：
//   - Tab菜单必须指定上级菜单，且上级必须存在并为普通菜单（MenuType=0）；
//   - 修改为 Tab菜单时，自身不能已挂有非按钮子菜单（MenuType!=3）；
//   - 非按钮菜单（MenuType!=3）不允许挂载在已有的 Tab菜单下，防止构造 Tab 套子菜单。
func (c *SysMenusService) validateTabMenu(ctx context.Context, q utils.TreeQuerier, dataForm *models.MenusForm, isUpdate bool) error {
	if dataForm.MenuType == models.MenuTypeTab {
		if dataForm.ParentId <= 0 {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "Tab菜单必须指定上级菜单")
		}
		parentType, err := database.GetScalar[int16](ctx, q, "SELECT menu_type FROM db_sys_menus WHERE id=$1", dataForm.ParentId)
		if database.IsNoRows(err) {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "上级菜单不存在")
		}
		if err != nil {
			return err
		}
		if parentType != models.MenuTypeMenu {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "Tab菜单的上级只能是普通菜单")
		}
		if isUpdate {
			hasSubMenu, err := database.GetScalar[bool](ctx, q,
				"SELECT EXISTS (SELECT 1 FROM db_sys_menus WHERE parent_id=$1 AND menu_type<>$2)",
				dataForm.Id, models.MenuTypeButton)
			if err != nil {
				return err
			}
			if hasSubMenu {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "该菜单下存在子菜单，请先移除或调整子菜单后再改为Tab菜单")
			}
		}
		return nil
	}

	if dataForm.MenuType != models.MenuTypeButton && dataForm.ParentId > 0 {
		parentType, err := database.GetScalar[int16](ctx, q, "SELECT menu_type FROM db_sys_menus WHERE id=$1", dataForm.ParentId)
		if err != nil && !database.IsNoRows(err) {
			return err
		}
		if err == nil && parentType == models.MenuTypeTab {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, "Tab菜单下不能挂载子菜单")
		}
	}
	return nil
}

// Insert 新增菜单。菜单分组见 fixClass；Tab菜单父子结构校验见 validateTabMenu
func (c *SysMenusService) Insert(pnctx *pncontext.PnContext, dataForm *models.MenusForm) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	if err = c.validateTabMenu(ctx, pnctx.DB, dataForm, false); err != nil {
		return err
	}
	if err = c.fixClass(ctx, pnctx.DB, dataForm); err != nil {
		return err
	}
	sqlStr := `INSERT INTO db_sys_menus (
		menu_class, menu_type, parent_id, title, name, path, component, rank, redirect,
		icon, extra_icon, enter_transition, leave_transition, active_path, auths,
		frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag, show_link,
		show_parent, loged, created_at, updated_at
	) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8, $9,
		$10, $11, $12, $13, $14, $15,
		$16, $17, $18, $19, $20, $21,
		$22, $23, $24, $25
	)`
	_, err = pnctx.DB.Exec(ctx, sqlStr,
		dataForm.MenuClass, dataForm.MenuType, dataForm.ParentId, dataForm.Title, dataForm.Name,
		dataForm.Path, dataForm.Component, dataForm.Rank, dataForm.Redirect,
		dataForm.Icon, dataForm.ExtraIcon, dataForm.EnterTransition, dataForm.LeaveTransition,
		dataForm.ActivePath, utils.JsonbParam(dataForm.Auths),
		dataForm.FrameSrc, dataForm.FrameLoading, dataForm.KeepAlive, dataForm.HiddenTag,
		dataForm.FixedTag, dataForm.ShowLink, dataForm.ShowParent, dataForm.Loged,
		dataForm.CreatedAt, dataForm.UpdatedAt,
	)
	if err = c.dupErr(err, dataForm); err != nil {
		return err
	}
	middleware.InvalidateMenuAuthCache()
	return nil
}

// dupErr 路由名称和别的菜单重复时（唯一索引 idx_db_sys_menus_name），换成说得出原因的提示；别的错误原样返回。
// 按钮行的 name 取自权限标识（见 fixAuths），按钮就说权限标识重复
func (c *SysMenusService) dupErr(err error, dataForm *models.MenusForm) error {
	msg := "路由名称已存在"
	if dataForm.MenuType == models.MenuTypeButton {
		msg = "权限标识已存在"
	}
	return utils.DupErr(err, map[string]string{"idx_db_sys_menus_name": msg})
}

// Update 修改菜单（事务内行锁校验存在性 + 祖先防环校验 + 菜单分组同步 + BuildUpsertSQL，杜绝并发删行 TOCTOU 与树环路）。
// 菜单分组见 fixClass；这一行下面的菜单、按钮（一层层往下）跟着它换到同一个分组，和改这一行在同一个事务里。
func (c *SysMenusService) Update(pnctx *pncontext.PnContext, dataForm *models.MenusForm) error {
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if _, err := database.GetScalar[int64](ctx, tx, "select id from db_sys_menus where id=$1 for update", dataForm.Id); err != nil {
			if database.IsNoRows(err) {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "菜单不存在")
			}
			return err
		}
		if err := utils.CheckNoTreeCycle(ctx, tx, "db_sys_menus", dataForm.Id, int64(dataForm.ParentId)); err != nil {
			return err
		}
		if err := c.validateTabMenu(ctx, tx, dataForm, true); err != nil {
			return err
		}
		if err := c.fixClass(ctx, tx, dataForm); err != nil {
			return err
		}

		// 零反射显式位置参数 UPDATE：不改 created_at；文本列空串沿用原值（与既有 BuildUpsertSQL 行为保持一致）。
		sqlStr := `UPDATE db_sys_menus SET
			menu_class=$1, menu_type=$2, parent_id=$3,
			title=CASE WHEN $4 <> '' THEN $4 ELSE title END,
			name=CASE WHEN $5 <> '' THEN $5 ELSE name END,
			path=CASE WHEN $6 <> '' THEN $6 ELSE path END,
			component=CASE WHEN $7 <> '' THEN $7 ELSE component END,
			rank=$8,
			redirect=CASE WHEN $9 <> '' THEN $9 ELSE redirect END,
			icon=CASE WHEN $10 <> '' THEN $10 ELSE icon END,
			extra_icon=CASE WHEN $11 <> '' THEN $11 ELSE extra_icon END,
			enter_transition=CASE WHEN $12 <> '' THEN $12 ELSE enter_transition END,
			leave_transition=CASE WHEN $13 <> '' THEN $13 ELSE leave_transition END,
			active_path=CASE WHEN $14 <> '' THEN $14 ELSE active_path END,
			auths=$15,
			frame_src=CASE WHEN $16 <> '' THEN $16 ELSE frame_src END,
			frame_loading=$17, keep_alive=$18, hidden_tag=$19, fixed_tag=$20,
			show_link=$21, show_parent=$22, loged=$23, updated_at=$24
			WHERE id=$25`
		if _, err := tx.Exec(ctx, sqlStr,
			dataForm.MenuClass, dataForm.MenuType, dataForm.ParentId,
			dataForm.Title, dataForm.Name, dataForm.Path, dataForm.Component,
			dataForm.Rank, dataForm.Redirect, dataForm.Icon, dataForm.ExtraIcon,
			dataForm.EnterTransition, dataForm.LeaveTransition, dataForm.ActivePath,
			utils.JsonbParam(dataForm.Auths), dataForm.FrameSrc,
			dataForm.FrameLoading, dataForm.KeepAlive, dataForm.HiddenTag, dataForm.FixedTag,
			dataForm.ShowLink, dataForm.ShowParent, dataForm.Loged, dataForm.UpdatedAt,
			dataForm.Id,
		); err != nil {
			return c.dupErr(err, dataForm)
		}
		// 用 UNION（不是 UNION ALL）：上下级万一成了环也停得下来；这一行下面的菜单、按钮跟着它换到同一个菜单分组
		_, err := tx.Exec(ctx, `WITH RECURSIVE sub(id) AS (
				SELECT id FROM db_sys_menus WHERE parent_id = $1
				UNION
				SELECT m.id FROM db_sys_menus m JOIN sub s ON m.parent_id = s.id)
			UPDATE db_sys_menus SET menu_class = $2 WHERE id IN (SELECT id FROM sub) AND menu_class <> $2`,
			dataForm.Id, dataForm.MenuClass)
		return err
	})
	if err == nil {
		middleware.InvalidateMenuAuthCache()
	}
	return err
}

// Delete 批量删除菜单，使用 ANY($1) 参数化数组替代动态 IN 拼接。
func (c *SysMenusService) Delete(pnctx *pncontext.PnContext, ids []int64) (err error) {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.Exec(ctx, "delete from db_sys_menus where id = any($1)", database.Array(ids))
	if err == nil {
		middleware.InvalidateMenuAuthCache()
	}
	return err
}
