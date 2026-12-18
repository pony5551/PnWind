package sysmgr

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/middleware"
	"github.com/pony5551/PnWind/syscore/routers"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// MenuSyncMissingPage 表示后端已注册但 db_sys_menus 尚未建页面行的控制器（需人工在菜单树中安排挂点）。
type MenuSyncMissingPage struct {
	PoolName    string   `json:"pool_name"`
	Path        string   `json:"path"`
	PermPrefix  string   `json:"perm_prefix"`
	MenuClass   int16    `json:"menu_class"`
	ParentTitle string   `json:"parent_title"`
	Title       string   `json:"title"`
	Acts        []string `json:"acts"`
}

// MenuSyncMissingButton 表示父页面已存在、但缺少按钮权限行的 act，可一键幂等补齐。
type MenuSyncMissingButton struct {
	ParentID   int64  `json:"parent_id"`
	ParentName string `json:"parent_name"`
	MenuClass  int16  `json:"menu_class"`
	Act        string `json:"act"`
	PermKey    string `json:"perm_key"`
	Title      string `json:"title"`
	Loged      bool   `json:"loged"`
}

// MenuSyncPreviewResult 是菜单权限扫描预览结果。
type MenuSyncPreviewResult struct {
	ExistingButtons int                     `json:"existing_buttons"`
	MissingPages    []MenuSyncMissingPage   `json:"missing_pages"`
	MissingButtons  []MenuSyncMissingButton `json:"missing_buttons"`
}

// MenuSyncApplyResult 是菜单权限一键同步结果。
type MenuSyncApplyResult struct {
	InsertedButtons int                     `json:"inserted_buttons"`
	SkippedPages    []MenuSyncMissingPage   `json:"skipped_pages"`
	Applied         []MenuSyncMissingButton `json:"applied"`
}

var defaultActTitles = map[string]string{
	"list":          "列表",
	"add":           "添加",
	"edit":          "修改",
	"del":           "删除",
	"clear":         "清空",
	"switch":        "状态切换",
	"resetpwd":      "重置密码",
	"resettotp":     "重置两步验证",
	"setavatar":     "修改头像",
	"rolelist":      "角色列表",
	"rolesave":      "分配角色",
	"deptlist":      "部门列表",
	"menusetget":    "获取角色权限",
	"menusetsave":   "保存角色权限",
	"menulist":      "菜单列表",
	"loadsysconfig": "加载设置",
	"get":           "查询",
	"password":      "修改密码",
}

func actDisplayTitle(act string) string {
	if t, ok := defaultActTitles[strings.ToLower(act)]; ok {
		return t
	}
	return act
}

// SyncPreview 对比后端已注册路由表与 db_sys_menus 现有行，找出尚未入库的页面与缺失的按钮权限行。
func (c *SysMenusService) SyncPreview(pnctx *pncontext.PnContext, poolName string) (*MenuSyncPreviewResult, error) {
	if poolName == "" {
		poolName = "web"
	}
	app := pnctx.App
	if app == nil {
		app = core.GConfig
	}
	pages := routers.RegisteredPages(app, poolName)

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	type menuBrief struct {
		ID        int64  `db:"id"`
		Name      string `db:"name"`
		MenuType  int16  `db:"menu_type"`
		MenuClass int16  `db:"menu_class"`
	}
	rows, err := database.Select[menuBrief](ctx, pnctx.DB, `SELECT id, name, menu_type, menu_class FROM db_sys_menus`)
	if err != nil {
		return nil, err
	}

	pageByName := make(map[string]menuBrief, len(rows))
	btnExists := make(map[string]bool, len(rows))
	for _, r := range rows {
		if r.MenuType == models.MenuTypeButton {
			btnExists[r.Name] = true
		} else if r.Name != "" {
			pageByName[r.Name] = r
		}
	}

	res := &MenuSyncPreviewResult{
		MissingPages:   make([]MenuSyncMissingPage, 0),
		MissingButtons: make([]MenuSyncMissingButton, 0),
	}
	for _, p := range pages {
		if p.Public || p.HasPageMain() {
			continue
		}
		prefix := p.EffectivePermPrefix()
		acts := p.Acts()
		var guardedActs []string
		for _, a := range acts {
			if p.IsLoginOnly(a) {
				continue
			}
			guardedActs = append(guardedActs, a)
		}
		if len(guardedActs) == 0 {
			continue
		}
		parentMenu, hasPage := pageByName[prefix]
		if !hasPage {
			res.MissingPages = append(res.MissingPages, MenuSyncMissingPage{
				PoolName:    p.PoolName,
				Path:        p.Path,
				PermPrefix:  prefix,
				MenuClass:   p.MenuClass,
				ParentTitle: p.ParentTitle,
				Title:       p.Title,
				Acts:        guardedActs,
			})
			continue
		}
		for _, a := range guardedActs {
			permKey := p.PermKey(a)
			if btnExists[permKey] {
				res.ExistingButtons++
				continue
			}
			res.MissingButtons = append(res.MissingButtons, MenuSyncMissingButton{
				ParentID:   parentMenu.ID,
				ParentName: prefix,
				MenuClass:  parentMenu.MenuClass,
				Act:        a,
				PermKey:    permKey,
				Title:      actDisplayTitle(a),
				Loged:      p.IsAuditAct(a),
			})
		}
	}
	return res, nil
}

// SyncApply 按扫描结果幂等补齐缺失的按钮权限行（不覆写任何已存在菜单项的标题、图标、排序或日志标记）。
func (c *SysMenusService) SyncApply(pnctx *pncontext.PnContext, poolName string) (*MenuSyncApplyResult, error) {
	preview, err := c.SyncPreview(pnctx, poolName)
	if err != nil {
		return nil, err
	}
	out := &MenuSyncApplyResult{
		SkippedPages: preview.MissingPages,
		Applied:      make([]MenuSyncMissingButton, 0, len(preview.MissingButtons)),
	}
	if len(preview.MissingButtons) == 0 {
		return out, nil
	}

	err = pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()
		now := time.Now()
		for i, btn := range preview.MissingButtons {
			exists, err := database.GetScalar[bool](ctx, tx, `SELECT EXISTS(SELECT 1 FROM db_sys_menus WHERE menu_type = 3 AND name = $1)`, btn.PermKey)
			if err != nil {
				return err
			}
			if exists {
				continue
			}
			authJSON, err := json.Marshal(btn.PermKey)
			if err != nil {
				return err
			}
			// 每一列都显式给非 NULL 默认值，避免出现 NULL 导致菜单全量扫描失败
			_, err = tx.Exec(ctx, `
INSERT INTO db_sys_menus (
	menu_class, menu_type, parent_id, title, name, path, component, rank,
	redirect, icon, extra_icon, enter_transition, leave_transition, active_path,
	auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag,
	show_link, show_parent, loged, created_at, updated_at
) VALUES (
	$1, 3, $2, $3, $4, '', '', $5,
	'', '', '', '', '', '',
	$6::jsonb, '', true, false, false, false,
	true, false, $7, $8, $8
)`,
				btn.MenuClass, btn.ParentID, btn.Title, btn.PermKey, 50+i,
				utils.JsonbParam(authJSON), btn.Loged, now,
			)
			if err != nil {
				return err
			}
			out.InsertedButtons++
			out.Applied = append(out.Applied, btn)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if out.InsertedButtons > 0 {
		middleware.InvalidateMenuAuthCache()
	}
	return out, nil
}
