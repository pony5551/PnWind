package models

import "testing"

// 令牌是哪一种人的，决定它能用哪个菜单分组、算不算超级管理员、能不能当"用户"取编号：
// 管理员表和用户表的 user_id 可能一样，这三处都要连 user_type 一起看。
func TestTokenKind(t *testing.T) {
	admin := &SysTokenList{UserType: UserTypeAdmin, UserId: "superadmin"}
	user := &SysTokenList{UserType: UserTypeUser, UserId: "superadmin"} // 用户表里叫这个编号的人
	odd := &SysTokenList{UserType: 9, UserId: "superadmin"}

	if admin.MenuClass() != MenuClassAdmin || user.MenuClass() != MenuClassUser {
		t.Fatalf("菜单分组不对：管理员 %d，用户 %d", admin.MenuClass(), user.MenuClass())
	}
	if c := odd.MenuClass(); c == MenuClassAdmin || c == MenuClassUser {
		t.Fatalf("认不出是哪一种人的令牌，不该对上任何一个菜单分组，得到 %d", c)
	}
	if !admin.IsSuperAdmin() || user.IsSuperAdmin() || odd.IsSuperAdmin() {
		t.Fatal("只有管理员表里的 superadmin 算超级管理员")
	}
	if (&SysTokenList{UserType: UserTypeAdmin, UserId: "u100001"}).IsSuperAdmin() {
		t.Fatal("别的管理员不算超级管理员")
	}

	if got := UserIdOf(user); got != "superadmin" {
		t.Fatalf("用户的令牌应当取得到编号，得到 %q", got)
	}
	var none *SysTokenList
	for name, token := range map[string]any{"管理员": admin, "认不出的": odd, "空指针": none, "nil": nil, "别的类型": "x"} {
		if got := UserIdOf(token); got != "" {
			t.Errorf("%s不该当成用户，得到编号 %q", name, got)
		}
	}
}
