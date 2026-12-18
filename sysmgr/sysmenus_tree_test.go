package sysmgr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	log "github.com/pony5551/PnWind/core/pnlogrus"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// TestReadLevelMenuMemCycleAndDepthSafety 验证构造自环、二元环与超深树（20 层）数据时，
// ReadLevelMenuMem 与 ReadLevelMenuMemForMain 均安全返回、绝不发生栈溢出，且深度受 utils.MaxTreeDepth 限制。
func TestReadLevelMenuMemCycleAndDepthSafety(t *testing.T) {
	svc := &SysMenusService{}

	// 1. 构造含自环（10->10）、二元环（20->21->20）与正常节点（1->2）的测试菜单切片
	cyclicMenus := []models.SysMenus{
		{Id: 1, ParentId: 0, MenuType: 0, Title: "目录1", Name: "m_dir1", Path: "/dir1", Auths: json.RawMessage(`""`)},
		{Id: 2, ParentId: 1, MenuType: 0, Title: "页面1", Name: "m_page1", Path: "/dir1/page1", Auths: json.RawMessage(`""`)},
		{Id: 10, ParentId: 10, MenuType: 0, Title: "自环节点", Name: "m_self", Path: "/self", Auths: json.RawMessage(`""`)},
		{Id: 20, ParentId: 0, MenuType: 0, Title: "二元环A", Name: "m_cyc_a", Path: "/cyc_a", Auths: json.RawMessage(`""`)},
		{Id: 21, ParentId: 20, MenuType: 0, Title: "二元环B", Name: "m_cyc_b", Path: "/cyc_b", Auths: json.RawMessage(`""`)},
		// 人为把 20 再次挂在 21 下面形成环
		{Id: 20, ParentId: 21, MenuType: 0, Title: "二元环A回边", Name: "m_cyc_a_back", Path: "/cyc_a", Auths: json.RawMessage(`""`)},
	}

	// 从根节点 0 开始组装（触发二元环检测）
	root1 := &SysMenusListRoot{Data: []SysMenusListItem{}}
	svc.ReadLevelMenuMem(nil, cyclicMenus, root1, 0, "", "", true)
	if len(root1.Data) != 2 {
		t.Fatalf("期望顶层有 2 个目录节点，实际 %d", len(root1.Data))
	}

	// 从自环节点 parentId=10 直接发起查询（模拟 ?parentId=10）
	rootSelf := &SysMenusListRoot{Data: []SysMenusListItem{}}
	svc.ReadLevelMenuMem(nil, cyclicMenus, rootSelf, 10, "", "", true)
	if len(rootSelf.Data) != 0 {
		t.Fatalf("自环 parentId=10 应被 visited 跳过，实际返回 %d 条", len(rootSelf.Data))
	}

	// 主菜单路由组装（含权限过滤与不过滤两条路径）
	mainRoot := &SysMenusListRoot{Data: []SysMenusListItem{}}
	svc.ReadLevelMenuMemForMain(nil, cyclicMenus, mainRoot, 0, "", "", true, 0, nil)
	if len(mainRoot.Data) != 2 {
		t.Fatalf("主菜单期望顶层 2 项，实际 %d", len(mainRoot.Data))
	}
	mainSelf := &SysMenusListRoot{Data: []SysMenusListItem{}}
	svc.ReadLevelMenuMemForMain(nil, cyclicMenus, mainSelf, 10, "", "", true, 0, nil)
	if len(mainSelf.Data) != 0 {
		t.Fatalf("主菜单自环 parentId=10 应跳过，实际返回 %d", len(mainSelf.Data))
	}

	// 2. 构造 25 层超深链，断言被截断在 utils.MaxTreeDepth 层以内
	deepMenus := make([]models.SysMenus, 0, 25)
	for i := int64(1); i <= 25; i++ {
		deepMenus = append(deepMenus, models.SysMenus{
			Id:       i,
			ParentId: i - 1,
			MenuType: 0,
			Title:    fmt.Sprintf("层%d", i),
			Name:     fmt.Sprintf("m_lv_%d", i),
			Path:     fmt.Sprintf("/lv/%d", i),
			Auths:    json.RawMessage(`""`),
		})
	}
	deepRoot := &SysMenusListRoot{Data: []SysMenusListItem{}}
	svc.ReadLevelMenuMem(nil, deepMenus, deepRoot, 0, "", "", true)
	gotDepth := measureTreeDepth(deepRoot.Data)
	if gotDepth != utils.MaxTreeDepth {
		t.Fatalf("超深菜单树应当截断在 %d 层，实际深度 %d", utils.MaxTreeDepth, gotDepth)
	}
}

func measureTreeDepth(nodes []SysMenusListItem) int {
	if len(nodes) == 0 {
		return 0
	}
	best := 0
	for _, n := range nodes {
		d := 1
		if rawChildren, ok := n["children"].([]interface{}); ok {
			sub := make([]SysMenusListItem, 0, len(rawChildren))
			for _, c := range rawChildren {
				if item, ok := c.(SysMenusListItem); ok {
					sub = append(sub, item)
				}
			}
			d += measureTreeDepth(sub)
		}
		if d > best {
			best = d
		}
	}
	return best
}

// TestPageParamsNormalize 验证分页参数上限与偏移量计算不会溢出或返回负数。
func TestPageParamsNormalize(t *testing.T) {
	cases := []struct {
		name       string
		pageSize   int64
		page       int64
		defSize    int64
		wantLimit  int64
		wantOffset int64
	}{
		{"默认值", 0, 0, 20, 20, 0},
		{"负数归默认", -5, -1, 100, 100, 0},
		{"正常第3页", 50, 3, 20, 50, 100},
		{"上限1000", 1000, 1, 20, 1000, 0},
		{"超限截断", 999999, 1, 20, models.MaxPageSize, 0},
		{"极大值不溢出", math.MaxInt64, math.MaxInt64, 20, models.MaxPageSize, (models.MaxCurrentPage - 1) * models.MaxPageSize},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := models.PageParams{PageSize: tc.pageSize, CurrentPage: tc.page}
			limit, offset := p.Normalize(tc.defSize)
			if limit != tc.wantLimit || offset != tc.wantOffset {
				t.Fatalf("got (limit=%d, offset=%d), want (%d, %d)", limit, offset, tc.wantLimit, tc.wantOffset)
			}
		})
	}
}

// TestMenuClassRolesAndAllow 验证双菜单分组下主菜单的 meta.roles（管理菜单 r_Admin、用户菜单 r_Users）
// 及 menuAllow 仅对管理员通道的 superadmin 免过滤，防止普通用户同名绕过菜单权限裁剪。
func TestMenuClassRolesAndAllow(t *testing.T) {
	svc := &SysMenusService{}
	menus := []models.SysMenus{
		{Id: 1, MenuClass: models.MenuClassAdmin, MenuType: 0, ParentId: 0, Title: "管理页", Name: "m_admin_page", Path: "/admin", Auths: json.RawMessage(`""`)},
		{Id: 2, MenuClass: models.MenuClassUser, MenuType: 0, ParentId: 0, Title: "用户页", Name: "m_user_page", Path: "/user", Auths: json.RawMessage(`""`)},
	}

	root := &SysMenusListRoot{Data: []SysMenusListItem{}}
	svc.ReadLevelMenuMemForMain(nil, menus, root, 0, "", "", true, 0, nil)
	if len(root.Data) != 2 {
		t.Fatalf("期望 2 条菜单，实际 %d", len(root.Data))
	}
	adminMeta := root.Data[0]["meta"].(SysMenusListItemMate)
	userMeta := root.Data[1]["meta"].(SysMenusListItemMate)
	if roles := adminMeta["roles"].([]string); len(roles) != 1 || roles[0] != "r_Admin" {
		t.Fatalf("管理菜单 meta.roles 期望 [r_Admin]，实际 %v", roles)
	}
	if roles := userMeta["roles"].([]string); len(roles) != 1 || roles[0] != "r_Users" {
		t.Fatalf("用户菜单 meta.roles 期望 [r_Users]，实际 %v", roles)
	}

	adminSuper := &pncontext.PnContext{TokenList: &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: "superadmin"}}
	if got := menuAllow(adminSuper); got != nil {
		t.Fatalf("管理员 superadmin 的 menuAllow 应返回 nil，实际 %v", got)
	}
	userSameID := &pncontext.PnContext{TokenList: &models.SysTokenList{UserType: models.UserTypeUser, UserId: "superadmin", UserMenuSet: []string{"m_myprofile"}}}
	gotUser := menuAllow(userSameID)
	if gotUser == nil || !gotUser["m_myprofile"] || gotUser["m_sysdept"] {
		t.Fatalf("普通用户通道即使 user_id=superadmin 也必须按 UserMenuSet 过滤，实际 %v", gotUser)
	}
}

// TestPageGetMainMenuSuperAdminSecurityNotice 端到端验证 getmainmenu 接口的超管初始默认密码安全提示契约：
//   - 管理员 superadmin 且 must_change_pwd=true  → code=0、正常菜单 data、非空告警 message；
//   - 管理员 superadmin 且 must_change_pwd=false → code=0、正常菜单 data、message==""；
//   - 管理员 superadmin 且查库无行（ErrNoRows）  → code=0、正常菜单 data、message==""；
//   - 管理员 superadmin 且查库异常               → 记告警日志，不阻断菜单返回，message==""；
//   - 普通管理员（非 superadmin）                → 不查 db_sys_admin，message==""；
//   - 普通用户通道（UserTypeUser，即使同名 superadmin）→ 不查 db_sys_admin，message==""。
func TestPageGetMainMenuSuperAdminSecurityNotice(t *testing.T) {
	type mainMenuResp struct {
		Code    int              `json:"code"`
		Message string           `json:"message"`
		Data    []map[string]any `json:"data"`
	}

	call := func(t *testing.T, db database.DB, token *models.SysTokenList) mainMenuResp {
		t.Helper()
		cont := &SysMenusCont{}
		app := fiber.New()
		app.Get("/getmainmenu", func(ctx fiber.Ctx) error {
			pnctx := &pncontext.PnContext{
				Ctx:       ctx,
				DB:        db,
				TokenList: token,
			}
			return cont.Page_getmainmenu(pnctx)
		})
		req, err := http.NewRequest(http.MethodGet, "/getmainmenu", nil)
		if err != nil {
			t.Fatalf("构造请求失败: %v", err)
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("执行 getmainmenu 失败: %v", err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("期望 HTTP 200，实际 %d", resp.StatusCode)
		}
		var out mainMenuResp
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			t.Fatalf("解析响应失败: %v", err)
		}
		return out
	}

	t.Run("superadmin_must_change_pwd_true", func(t *testing.T) {
		db, st := openRecSQLDB(t)
		st.mustChangePwd = true
		tok := &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: utils.SuperAdminUserID}
		got := call(t, db, tok)
		if got.Code != 0 {
			t.Fatalf("期望 code=0，实际 %d", got.Code)
		}
		if len(got.Data) != 1 || got.Data[0]["name"] != "m_sysadmin" {
			t.Fatalf("期望返回管理菜单 m_sysadmin，实际 %+v", got.Data)
		}
		if got.Message != superAdminDefaultPwdNotice {
			t.Fatalf("期望安全警告 %q，实际 %q", superAdminDefaultPwdNotice, got.Message)
		}
		if st.adminNoticeQueries != 1 || len(st.adminNoticeArgs) != 1 || len(st.adminNoticeArgs[0]) != 1 || st.adminNoticeArgs[0][0] != utils.SuperAdminUserID {
			t.Fatalf("期望精确查询 1 次 superadmin 状态，实际 count=%d args=%+v", st.adminNoticeQueries, st.adminNoticeArgs)
		}
	})

	t.Run("superadmin_must_change_pwd_false", func(t *testing.T) {
		db, st := openRecSQLDB(t)
		st.mustChangePwd = false
		tok := &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: utils.SuperAdminUserID}
		got := call(t, db, tok)
		if got.Code != 0 || len(got.Data) != 1 || got.Message != "" {
			t.Fatalf("已改密超管应返回正常菜单且 message 为空，实际 %+v", got)
		}
		if st.adminNoticeQueries != 1 {
			t.Fatalf("期望查询 1 次，实际 %d", st.adminNoticeQueries)
		}
	})

	t.Run("superadmin_no_rows", func(t *testing.T) {
		db, st := openRecSQLDB(t)
		st.mustChangePwdNoRows = true
		tok := &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: utils.SuperAdminUserID}
		got := call(t, db, tok)
		if got.Code != 0 || len(got.Data) != 1 || got.Message != "" {
			t.Fatalf("无匹配超管行时应忽略 ErrNoRows 返回空 message，实际 %+v", got)
		}
		if st.adminNoticeQueries != 1 {
			t.Fatalf("期望查询 1 次，实际 %d", st.adminNoticeQueries)
		}
	})

	t.Run("normal_admin_skips_db_query", func(t *testing.T) {
		db, st := openRecSQLDB(t)
		st.mustChangePwd = true
		tok := &models.SysTokenList{
			UserType:    models.UserTypeAdmin,
			UserId:      "u_normal_admin",
			UserMenuSet: []string{"m_sysadmin"},
		}
		got := call(t, db, tok)
		if got.Code != 0 || len(got.Data) != 1 || got.Message != "" {
			t.Fatalf("普通管理员应返回自身菜单且 message 恒为空，实际 %+v", got)
		}
		if st.adminNoticeQueries != 0 {
			t.Fatalf("普通管理员不应查询 db_sys_admin，实际查询 %d 次", st.adminNoticeQueries)
		}
	})

	t.Run("normal_user_named_superadmin_skips_db_query", func(t *testing.T) {
		db, st := openRecSQLDB(t)
		st.mustChangePwd = true
		tok := &models.SysTokenList{
			UserType:    models.UserTypeUser,
			UserId:      utils.SuperAdminUserID,
			UserMenuSet: []string{"m_myprofile"},
		}
		got := call(t, db, tok)
		if got.Code != 0 || len(got.Data) != 1 || got.Data[0]["name"] != "m_myprofile" || got.Message != "" {
			t.Fatalf("普通用户通道即使同名 superadmin 应仅返用户菜单且 message 恒为空，实际 %+v", got)
		}
		if st.adminNoticeQueries != 0 {
			t.Fatalf("普通用户通道不应查询 db_sys_admin，实际查询 %d 次", st.adminNoticeQueries)
		}
	})

	t.Run("db_error_logs_warning_without_blocking_menu", func(t *testing.T) {
		db, st := openRecSQLDB(t)
		st.mustChangePwdErr = errors.New("simulated db error")

		logDir := t.TempDir()
		if err := log.SetDir(logDir); err != nil {
			t.Fatalf("设置临时日志目录失败: %v", err)
		}
		log.InitZapLog(false)
		t.Cleanup(func() { _ = log.Close() })

		tok := &models.SysTokenList{UserType: models.UserTypeAdmin, UserId: utils.SuperAdminUserID}
		got := call(t, db, tok)
		if got.Code != 0 || len(got.Data) != 1 || got.Message != "" {
			t.Fatalf("查库异常不得阻断菜单返回且 message 应为空，实际 %+v", got)
		}
		if st.adminNoticeQueries != 1 {
			t.Fatalf("期望尝试查询 1 次，实际 %d", st.adminNoticeQueries)
		}

		// 关闭文件句柄后检查临时目录内确实写入了 WARN 日志
		_ = log.Close()
		matches, err := filepath.Glob(filepath.Join(logDir, "*", "*-mylog.log"))
		if err != nil || len(matches) == 0 {
			t.Fatalf("未找到写入的日志文件: matches=%v err=%v", matches, err)
		}
		raw, err := os.ReadFile(matches[0])
		if err != nil {
			t.Fatalf("读取日志文件失败: %v", err)
		}
		content := string(raw)
		if !strings.Contains(content, `"level":"WARN"`) || !strings.Contains(content, "simulated db error") {
			t.Fatalf("查库异常应记录 WARN 级别日志，实际日志内容: %s", content)
		}
	})
}

// TestReadLevelMenuMemForMainTabMenu 验证 menu_type=4（Tab菜单）在主菜单路由树组装中的完整语义：
//   - 超管：完整返回父子结构，meta.menuType=4 且各自 meta.auths 完整；
//   - 纯 Tab 容器（父无直接按钮）：按子 Tab 权限精准裁剪，两者皆无权（即使 allow 误含父名）整项裁掉；
//   - 混合节点（父自身有按钮且下挂 Tab 子页）：仅授父按钮留父裁子，仅授子 Tab 留父（空 auths）加子 Tab。
func TestReadLevelMenuMemForMainTabMenu(t *testing.T) {
	svc := &SysMenusService{}

	pureContainerMenus := []models.SysMenus{
		{Id: 100, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeMenu, ParentId: 0, Title: "租机代理", Name: "m_rental_agent", Path: "/sysmgr/rental/agent", Rank: 1, ShowLink: true, Auths: json.RawMessage(`""`)},
		{Id: 101, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeTab, ParentId: 100, Title: "机主代理", Name: "m_owner_agent", Path: "/sysmgr/rental/owner/index", Rank: 1, ShowLink: true, Auths: json.RawMessage(`""`)},
		{Id: 102, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeButton, ParentId: 101, Title: "列表", Name: "m_owner_agent:list", Rank: 1, ShowLink: true, Auths: json.RawMessage(`"m_owner_agent:list"`)},
		{Id: 103, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeTab, ParentId: 100, Title: "销售代理", Name: "m_sales_agent", Path: "/sysmgr/rental/sales/index", Rank: 2, ShowLink: true, Auths: json.RawMessage(`""`)},
		{Id: 104, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeButton, ParentId: 103, Title: "列表", Name: "m_sales_agent:list", Rank: 1, ShowLink: true, Auths: json.RawMessage(`"m_sales_agent:list"`)},
	}

	t.Run("superadmin_returns_full_tab_tree", func(t *testing.T) {
		root := &SysMenusListRoot{Data: []SysMenusListItem{}}
		svc.ReadLevelMenuMemForMain(nil, pureContainerMenus, root, 0, "", "", true, 0, nil)
		if len(root.Data) != 1 {
			t.Fatalf("超管期望返回 1 个父容器，实际 %d", len(root.Data))
		}
		parent := root.Data[0]
		parentMeta := parent["meta"].(SysMenusListItemMate)
		if parentMeta["menuType"] != int16(models.MenuTypeMenu) {
			t.Fatalf("父节点 meta.menuType 期望 0，实际 %#v", parentMeta["menuType"])
		}
		children, ok := parent["children"].([]interface{})
		if !ok || len(children) != 2 {
			t.Fatalf("超管期望返回 2 个 Tab 子项，实际 %#v", parent["children"])
		}
		tab1 := children[0].(SysMenusListItem)
		tab1Meta := tab1["meta"].(SysMenusListItemMate)
		if tab1["name"] != "m_owner_agent" || tab1Meta["menuType"] != int16(models.MenuTypeTab) {
			t.Fatalf("首个 Tab 节点异常: name=%v meta=%#v", tab1["name"], tab1Meta)
		}
		if auths := tab1Meta["auths"].([]string); len(auths) != 1 || auths[0] != "m_owner_agent:list" {
			t.Fatalf("首个 Tab 按钮权限异常: %#v", auths)
		}
		tab2 := children[1].(SysMenusListItem)
		tab2Meta := tab2["meta"].(SysMenusListItemMate)
		if tab2["name"] != "m_sales_agent" || tab2Meta["menuType"] != int16(models.MenuTypeTab) {
			t.Fatalf("第二个 Tab 节点异常: name=%v meta=%#v", tab2["name"], tab2Meta)
		}
		if auths := tab2Meta["auths"].([]string); len(auths) != 1 || auths[0] != "m_sales_agent:list" {
			t.Fatalf("第二个 Tab 按钮权限异常: %#v", auths)
		}
	})

	t.Run("pure_container_only_tab1", func(t *testing.T) {
		root := &SysMenusListRoot{Data: []SysMenusListItem{}}
		allow := map[string]bool{"m_owner_agent:list": true}
		svc.ReadLevelMenuMemForMain(nil, pureContainerMenus, root, 0, "", "", true, 0, allow)
		if len(root.Data) != 1 {
			t.Fatalf("仅授机主代理时应保留父容器，实际 %d", len(root.Data))
		}
		children := root.Data[0]["children"].([]interface{})
		if len(children) != 1 || children[0].(SysMenusListItem)["name"] != "m_owner_agent" {
			t.Fatalf("期望仅含 [m_owner_agent]，实际 %#v", children)
		}
	})

	t.Run("pure_container_only_tab2", func(t *testing.T) {
		root := &SysMenusListRoot{Data: []SysMenusListItem{}}
		allow := map[string]bool{"m_sales_agent:list": true}
		svc.ReadLevelMenuMemForMain(nil, pureContainerMenus, root, 0, "", "", true, 0, allow)
		if len(root.Data) != 1 {
			t.Fatalf("仅授销售代理时应保留父容器，实际 %d", len(root.Data))
		}
		children := root.Data[0]["children"].([]interface{})
		if len(children) != 1 || children[0].(SysMenusListItem)["name"] != "m_sales_agent" {
			t.Fatalf("期望仅含 [m_sales_agent]，实际 %#v", children)
		}
	})

	t.Run("pure_container_no_tab_prunes_parent_even_if_parent_in_allow", func(t *testing.T) {
		root := &SysMenusListRoot{Data: []SysMenusListItem{}}
		allow := map[string]bool{"m_rental_agent": true}
		svc.ReadLevelMenuMemForMain(nil, pureContainerMenus, root, 0, "", "", true, 0, allow)
		if len(root.Data) != 0 {
			t.Fatalf("子 Tab 均无权时（即使 allow 误含父节点名）应整项裁掉，实际返回 %#v", root.Data)
		}
	})

	hybridMenus := []models.SysMenus{
		{Id: 200, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeMenu, ParentId: 0, Title: "租机列表", Name: "m_rentals", Path: "/sysmgr/rental/list/index", Rank: 1, ShowLink: true, Auths: json.RawMessage(`""`)},
		{Id: 201, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeButton, ParentId: 200, Title: "列表", Name: "m_rentals:list", Rank: 1, ShowLink: true, Auths: json.RawMessage(`"m_rentals:list"`)},
		{Id: 202, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeTab, ParentId: 200, Title: "租机选购", Name: "m_rentals_buy", Path: "/sysmgr/rental/buy/index", Rank: 2, ShowLink: true, Auths: json.RawMessage(`""`)},
		{Id: 203, MenuClass: models.MenuClassAdmin, MenuType: models.MenuTypeButton, ParentId: 202, Title: "选购列表", Name: "m_rentals_buy:list", Rank: 1, ShowLink: true, Auths: json.RawMessage(`"m_rentals_buy:list"`)},
	}

	t.Run("hybrid_only_parent_button", func(t *testing.T) {
		root := &SysMenusListRoot{Data: []SysMenusListItem{}}
		allow := map[string]bool{"m_rentals:list": true}
		svc.ReadLevelMenuMemForMain(nil, hybridMenus, root, 0, "", "", true, 0, allow)
		if len(root.Data) != 1 {
			t.Fatalf("混合节点仅授父按钮时应保留父节点，实际 %d", len(root.Data))
		}
		parent := root.Data[0]
		if _, hasChildren := parent["children"]; hasChildren {
			t.Fatalf("无权子 Tab 时 children 应为空，实际 %#v", parent["children"])
		}
		auths := parent["meta"].(SysMenusListItemMate)["auths"].([]string)
		if len(auths) != 1 || auths[0] != "m_rentals:list" {
			t.Fatalf("父节点 auths 期望 [m_rentals:list]，实际 %#v", auths)
		}
	})

	t.Run("hybrid_only_child_tab_button", func(t *testing.T) {
		root := &SysMenusListRoot{Data: []SysMenusListItem{}}
		allow := map[string]bool{"m_rentals_buy:list": true}
		svc.ReadLevelMenuMemForMain(nil, hybridMenus, root, 0, "", "", true, 0, allow)
		if len(root.Data) != 1 {
			t.Fatalf("混合节点仅授子 Tab 按钮时应保留父容器，实际 %d", len(root.Data))
		}
		parent := root.Data[0]
		parentAuths := parent["meta"].(SysMenusListItemMate)["auths"].([]string)
		if len(parentAuths) != 0 {
			t.Fatalf("未授父按钮时父节点 auths 应为空，实际 %#v", parentAuths)
		}
		children := parent["children"].([]interface{})
		if len(children) != 1 || children[0].(SysMenusListItem)["name"] != "m_rentals_buy" {
			t.Fatalf("期望仅含子 Tab [m_rentals_buy]，实际 %#v", children)
		}
	})
}

type mockMenuStructQuerier struct {
	types      map[int64]int16
	hasSubMenu map[int64]bool
}

func (m *mockMenuStructQuerier) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (m *mockMenuStructQuerier) Query(_ context.Context, query string, args ...any) (pgx.Rows, error) {
	switch {
	case strings.Contains(query, "SELECT menu_type FROM db_sys_menus"):
		var id int64
		switch v := args[0].(type) {
		case int:
			id = int64(v)
		case int64:
			id = v
		}
		mt, ok := m.types[id]
		if !ok {
			return newMockRows([]string{"menu_type"}), nil
		}
		return newMockRows([]string{"menu_type"}, []any{mt}), nil
	case strings.Contains(query, "SELECT EXISTS (SELECT 1 FROM db_sys_menus WHERE parent_id=$1"):
		id := args[0].(int64)
		return newMockRows([]string{"exists"}, []any{m.hasSubMenu[id]}), nil
	default:
		return nil, fmt.Errorf("未预期的查询: %s", query)
	}
}

func (m *mockMenuStructQuerier) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	rows, err := m.Query(ctx, query, args...)
	if err != nil {
		return mockPgxErrRow{err: err}
	}
	return &mockPgxSingleRow{rows: rows}
}

// TestValidateTabMenuStructure 验证 Tab菜单（MenuType=4）增改结构校验的各类合法与拦截分支。
func TestValidateTabMenuStructure(t *testing.T) {
	svc := &SysMenusService{}
	q := &mockMenuStructQuerier{
		types: map[int64]int16{
			10: models.MenuTypeMenu,
			11: models.MenuTypeIframe,
			12: models.MenuTypeLink,
			13: models.MenuTypeButton,
			14: models.MenuTypeTab,
		},
		hasSubMenu: map[int64]bool{
			20: true,  // 有非按钮子菜单
			21: false, // 仅无子菜单或只有按钮
		},
	}

	assertBizErr := func(t *testing.T, err error, wantSubstr string) {
		t.Helper()
		var bizErr *pncontext.Error
		if !errors.As(err, &bizErr) || bizErr.Code != utils.Resp_code_paramParsel20002 {
			t.Fatalf("期望业务参数错误(-20002)，实际 err=%v", err)
		}
		if !strings.Contains(bizErr.Msg, wantSubstr) {
			t.Fatalf("错误提示 %q 不包含期望内容 %q", bizErr.Msg, wantSubstr)
		}
	}

	// 1. Tab菜单挂在根节点（parentId=0）拒绝
	assertBizErr(t, svc.validateTabMenu(context.Background(), q, &models.MenusForm{
		MenuType: models.MenuTypeTab, ParentId: 0,
	}, false), "必须指定上级菜单")

	// 2. Tab菜单挂在不存在的上级拒绝
	assertBizErr(t, svc.validateTabMenu(context.Background(), q, &models.MenusForm{
		MenuType: models.MenuTypeTab, ParentId: 999,
	}, false), "上级菜单不存在")

	// 3. Tab菜单挂在 iframe(1) / 外链(2) / 按钮(3) / Tab菜单(4) 下均拒绝
	for _, pid := range []int{11, 12, 13, 14} {
		assertBizErr(t, svc.validateTabMenu(context.Background(), q, &models.MenusForm{
			MenuType: models.MenuTypeTab, ParentId: pid,
		}, false), "Tab菜单的上级只能是普通菜单")
	}

	// 4. Tab菜单挂在普通菜单(0)下新增放行
	if err := svc.validateTabMenu(context.Background(), q, &models.MenusForm{
		MenuType: models.MenuTypeTab, ParentId: 10,
	}, false); err != nil {
		t.Fatalf("普通菜单下新增 Tab菜单应当放行，实际 err=%v", err)
	}

	// 5. 修改为 Tab菜单时，自身已有非按钮子菜单必须拒绝；仅含按钮或无子菜单时放行
	assertBizErr(t, svc.validateTabMenu(context.Background(), q, &models.MenusForm{
		Id: 20, MenuType: models.MenuTypeTab, ParentId: 10,
	}, true), "存在子菜单")

	if err := svc.validateTabMenu(context.Background(), q, &models.MenusForm{
		Id: 21, MenuType: models.MenuTypeTab, ParentId: 10,
	}, true); err != nil {
		t.Fatalf("无非按钮子菜单的节点改为 Tab菜单应当放行，实际 err=%v", err)
	}

	// 6. 非按钮子菜单（0/1/2）不能挂在 Tab菜单下；按钮（3）允许挂在 Tab菜单下
	for _, mt := range []int{models.MenuTypeMenu, models.MenuTypeIframe, models.MenuTypeLink} {
		assertBizErr(t, svc.validateTabMenu(context.Background(), q, &models.MenusForm{
			MenuType: mt, ParentId: 14,
		}, false), "Tab菜单下不能挂载子菜单")
	}
	if err := svc.validateTabMenu(context.Background(), q, &models.MenusForm{
		MenuType: models.MenuTypeButton, ParentId: 14,
	}, false); err != nil {
		t.Fatalf("Tab菜单下挂按钮权限应当放行，实际 err=%v", err)
	}
}
