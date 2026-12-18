// 文件职责：系统后台 RBAC 权限越权守卫与管理员头像白名单校验。
// 并发安全：无可变全局状态，所有校验均基于传入的 ctx / 事务或连接对象与请求认证上下文执行。
package utils

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"slices"
	"strings"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
)

const (
	// SuperAdminRoleCode 超级管理员角色编码，非超管严禁分配、编辑或删除。
	SuperAdminRoleCode = "r_AdminSuper"
	// MaxAvatarLength 头像数据最大字节长度（200KB）。
	MaxAvatarLength = 204800
)

var (
	// avatarDataURIPattern 仅允许常见位图图片格式的 base64 Data URI，严禁 image/svg+xml、text/html、javascript: 等可致 XSS 的内容。
	avatarDataURIPattern = regexp.MustCompile(`^data:image/(png|jpeg|jpg|webp|gif);base64,[A-Za-z0-9+/=]+$`)
	// avatarStaticPathPattern 仅允许不含 ".." 的站内相对静态图片路径。
	avatarStaticPathPattern = regexp.MustCompile(`^/[a-zA-Z0-9._/-]+\.(png|jpe?g|webp|gif)$`)
)

// RbacQuerier 同时兼容 *sqlx.DB 与 *sqlx.Tx，供事务内外的 RBAC 守卫共用。
type RbacQuerier interface {
	GetContext(ctx context.Context, dest any, query string, args ...any) error
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
}

var (
	_ RbacQuerier = (*sqlx.DB)(nil)
	_ RbacQuerier = (*sqlx.Tx)(nil)
)

// IsSuperAdmin 判断当前请求操作者是否为超级管理员（同时核验 user_type=1 管理员与 user_id=superadmin，防普通用户同名越权）。
func IsSuperAdmin(pnctx *pncontext.PnContext) bool {
	return pnctx != nil && pnctx.TokenList != nil &&
		pnctx.TokenList.GetUserType() == models.UserTypeAdmin &&
		pnctx.TokenList.GetUserId() == SuperAdminUserID
}

// CallerUserID 提取当前操作者的 user_id。
func CallerUserID(pnctx *pncontext.PnContext) string {
	if pnctx == nil || pnctx.TokenList == nil {
		return ""
	}
	return pnctx.TokenList.GetUserId()
}

// CallerMenuSet 提取当前操作者令牌快照中的权限键集合。
func CallerMenuSet(pnctx *pncontext.PnContext) map[string]bool {
	res := map[string]bool{}
	if pnctx == nil || pnctx.TokenList == nil {
		return res
	}
	if tk, ok := pnctx.TokenList.(*models.SysTokenList); ok && tk != nil {
		for _, k := range tk.UserMenuSet {
			res[k] = true
		}
	}
	return res
}

// CallerHasPerm 判断当前操作者是否具备指定权限键（superadmin 放行）。
func CallerHasPerm(pnctx *pncontext.PnContext, perm string) bool {
	if IsSuperAdmin(pnctx) {
		return true
	}
	return CallerMenuSet(pnctx)[perm]
}

// ValidateAvatar 校验管理员头像字段（允许空串、<=200KB 位图 base64 Data URI 或安全站内图片路径），阻断 SVG/javascript 存储型 XSS。
func ValidateAvatar(avatar string) error {
	if avatar == "" {
		return nil
	}
	if len(avatar) > MaxAvatarLength {
		return pncontext.NewError(Resp_code_paramParsel20002, "头像大小不能超过 200KB")
	}
	if avatarDataURIPattern.MatchString(avatar) {
		return nil
	}
	if avatarStaticPathPattern.MatchString(avatar) && !strings.Contains(avatar, "..") {
		return nil
	}
	return pncontext.NewError(Resp_code_paramParsel20002, "头像仅支持 PNG/JPEG/WEBP/GIF 图片或合法站内图片路径")
}

// EnsureNotProtectedAdmin 保护 superadmin 账号以及权限高于操作者自身范围的管理员不被非超管接管、重置密码、停用、删除或改角。
// allowSelf 为 true 时允许本人修改自身资料、头像或重置密码；删除/停用/改角色一律传 false。
func EnsureNotProtectedAdmin(ctx context.Context, q RbacQuerier, pnctx *pncontext.PnContext, targetIDs []int64, allowSelf bool) error {
	if len(targetIDs) == 0 {
		return nil
	}
	type adminPermSnap struct {
		UserId string               `db:"user_id"`
		Roles  database.StringArray `db:"roles"`
	}
	var targets []adminPermSnap
	if err := q.SelectContext(ctx, &targets, "SELECT user_id, roles FROM db_sys_admin WHERE id = ANY($1)", database.Array(targetIDs)); err != nil {
		return err
	}
	callerUID := CallerUserID(pnctx)
	superCaller := IsSuperAdmin(pnctx)

	// 收集非超管操作时需要核验权限边界的目标角色编码
	checkRoleSet := map[string]bool{}
	for _, t := range targets {
		if t.UserId == SuperAdminUserID {
			if allowSelf && superCaller {
				continue
			}
			return pncontext.NewError(Resp_code_authFail30002, "超级管理员账号受保护，无权执行此操作")
		}
		if superCaller {
			continue
		}
		if allowSelf && t.UserId == callerUID {
			continue
		}
		for _, rc := range t.Roles {
			if rc == SuperAdminRoleCode {
				return pncontext.NewError(Resp_code_authFail30002, "无权操作持有超级管理员角色的账号")
			}
			checkRoleSet[rc] = true
		}
	}
	if superCaller || len(checkRoleSet) == 0 {
		return nil
	}

	codes := make([]string, 0, len(checkRoleSet))
	for rc := range checkRoleSet {
		codes = append(codes, rc)
	}
	var menuSets []database.StringArray
	if err := q.SelectContext(ctx, &menuSets, "SELECT menuset FROM db_sys_role WHERE code = ANY($1)", database.Array(codes)); err != nil {
		return err
	}
	myMenus := CallerMenuSet(pnctx)
	for _, ms := range menuSets {
		for _, perm := range ms {
			if !myMenus[perm] {
				return pncontext.NewError(Resp_code_authFail30002, "无权操作权限高于自身范围的管理员账号")
			}
		}
	}
	return nil
}

// EnsureRolesAssignable 校验当前操作者是否有权把 roleCodes 分配给目标管理员（防 RBAC 垂直越权与自我提权）：
//  1. 非 superadmin 不得修改自己的角色；
//  2. 非 superadmin 不得分配 r_AdminSuper；
//  3. 所分配的每个角色都必须在 db_sys_role 中存在且启用（status = 1）；
//  4. 非 superadmin 分配角色所含全部权限键必须是操作者自身权限集合（UserMenuSet）的子集。
func EnsureRolesAssignable(ctx context.Context, q RbacQuerier, pnctx *pncontext.PnContext, targetAdminID int64, roleCodes []string) error {
	if IsSuperAdmin(pnctx) {
		return nil
	}
	uid := CallerUserID(pnctx)
	if targetAdminID > 0 {
		var selfID int64
		err := q.GetContext(ctx, &selfID, "SELECT id FROM db_sys_admin WHERE user_id = $1 AND deleted_at IS NULL", uid)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if selfID == targetAdminID {
			return pncontext.NewError(Resp_code_authFail30002, "不能修改自己的角色")
		}
	}
	if len(roleCodes) == 0 {
		return nil
	}

	// 去重并禁止分配 r_AdminSuper
	uniq := make([]string, 0, len(roleCodes))
	seen := make(map[string]bool, len(roleCodes))
	for _, code := range roleCodes {
		if code == SuperAdminRoleCode {
			return pncontext.NewError(Resp_code_authFail30002, "无权分配超级管理员角色")
		}
		if !seen[code] {
			seen[code] = true
			uniq = append(uniq, code)
		}
	}

	type roleRow struct {
		Code    string               `db:"code"`
		MenuSet database.StringArray `db:"menuset"`
	}
	var rows []roleRow
	if err := q.SelectContext(ctx, &rows, "SELECT code, menuset FROM db_sys_role WHERE code = ANY($1) AND status = 1", database.Array(uniq)); err != nil {
		return err
	}
	if len(rows) != len(uniq) {
		return pncontext.NewError(Resp_code_paramParsel20002, "包含不存在或已停用的角色编码")
	}

	myMenus := CallerMenuSet(pnctx)
	for _, r := range rows {
		for _, perm := range r.MenuSet {
			if !myMenus[perm] {
				return pncontext.NewError(Resp_code_authFail30002, "无权分配超出自身权限范围的角色")
			}
		}
	}
	return nil
}

// EnsureRoleEditable 校验当前操作者是否有权编辑或删除指定角色 ID 集合：
// 非 superadmin 不得修改/删除 r_AdminSuper、自身当前持有的角色，或原有权限超出自身范围的角色。
func EnsureRoleEditable(ctx context.Context, q RbacQuerier, pnctx *pncontext.PnContext, roleIDs ...int64) error {
	if IsSuperAdmin(pnctx) || len(roleIDs) == 0 {
		return nil
	}
	type rolePermSnap struct {
		Code    string               `db:"code"`
		MenuSet database.StringArray `db:"menuset"`
	}
	var rows []rolePermSnap
	if err := q.SelectContext(ctx, &rows, "SELECT code, menuset FROM db_sys_role WHERE id = ANY($1)", database.Array(roleIDs)); err != nil {
		return err
	}
	var myRoles []string
	if pnctx != nil && pnctx.TokenList != nil {
		myRoles = pnctx.TokenList.GetRoles()
	}
	myMenus := CallerMenuSet(pnctx)
	for _, r := range rows {
		if r.Code == SuperAdminRoleCode {
			return pncontext.NewError(Resp_code_authFail30002, "无权修改或删除超级管理员角色")
		}
		if slices.Contains(myRoles, r.Code) {
			return pncontext.NewError(Resp_code_authFail30002, "不能修改或删除自身所属的角色")
		}
		for _, perm := range r.MenuSet {
			if !myMenus[perm] {
				return pncontext.NewError(Resp_code_authFail30002, "无权修改或删除权限超出自身范围的角色")
			}
		}
	}
	return nil
}

// EnsureUserRolesValid 校验分配给普通用户（db_sys_users）的角色编码：
// 禁止分配超级管理员角色，且所分配角色须真实存在于 db_sys_role 且处于启用状态。
func EnsureUserRolesValid(ctx context.Context, q RbacQuerier, roleCodes []string) error {
	if len(roleCodes) == 0 {
		return nil
	}
	uniq := make([]string, 0, len(roleCodes))
	seen := make(map[string]bool, len(roleCodes))
	for _, code := range roleCodes {
		if code == SuperAdminRoleCode {
			return pncontext.NewError(Resp_code_authFail30002, "普通用户不能分配超级管理员角色")
		}
		if !seen[code] {
			seen[code] = true
			uniq = append(uniq, code)
		}
	}
	var validCodes []string
	if err := q.SelectContext(ctx, &validCodes, "SELECT code FROM db_sys_role WHERE code = ANY($1) AND status = 1", database.Array(uniq)); err != nil {
		return err
	}
	if len(validCodes) != len(uniq) {
		return pncontext.NewError(Resp_code_paramParsel20002, "包含不存在或已停用的角色编码")
	}
	return nil
}

// EnsureRoleMenuAssignable 校验角色权限保存请求的合法性：
//  1. 校验目标角色允许被当前操作者编辑（非超管禁改 r_AdminSuper 与自身所属角色）；
//  2. 非 superadmin 所授权限键必须全部在自身权限集合（UserMenuSet）内；
//  3. 所有非空权限键必须真实存在于 db_sys_menus.name，禁止写入伪造脏键。
func EnsureRoleMenuAssignable(ctx context.Context, q RbacQuerier, pnctx *pncontext.PnContext, roleID int64, requestedMenus []string) error {
	if err := EnsureRoleEditable(ctx, q, pnctx, roleID); err != nil {
		return err
	}
	if len(requestedMenus) == 0 {
		return nil
	}

	uniq := make([]string, 0, len(requestedMenus))
	seen := make(map[string]bool, len(requestedMenus))
	for _, k := range requestedMenus {
		if !seen[k] {
			seen[k] = true
			uniq = append(uniq, k)
		}
	}

	if !IsSuperAdmin(pnctx) {
		myMenus := CallerMenuSet(pnctx)
		for _, k := range uniq {
			if !myMenus[k] {
				return pncontext.NewError(Resp_code_authFail30002, "无权授予超出自身范围的权限")
			}
		}
	}

	var validNames []string
	if err := q.SelectContext(ctx, &validNames, "SELECT name FROM db_sys_menus WHERE name = ANY($1)", database.Array(uniq)); err != nil {
		return err
	}
	if len(validNames) != len(uniq) {
		return pncontext.NewError(Resp_code_paramParsel20002, "权限列表包含不存在的菜单或按钮标识")
	}
	return nil
}

// SameStringSet 比较两个角色编码集合是否内容一致（忽略顺序与重复项），用于判断 edit 请求是否真正改动了角色。
func SameStringSet(a, b []string) bool {
	sa := slices.Clone(a)
	sb := slices.Clone(b)
	slices.Sort(sa)
	slices.Sort(sb)
	sa = slices.Compact(sa)
	sb = slices.Compact(sb)
	return slices.Equal(sa, sb)
}
