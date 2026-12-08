package sysmgr

import (
	"encoding/json"
	"fmt"
	"math"
	"testing"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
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
