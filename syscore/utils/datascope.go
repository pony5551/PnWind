package utils

import (
	"context"
	"database/sql"
	"errors"
	"slices"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
	pg "github.com/lib/pq"
)

// SuperAdminUserID 系统超级管理员保留 user_id 常量。
const SuperAdminUserID = "superadmin"

// DataScope 描述当前已认证操作者在无 ORM 场景下的服务端可信数据可见范围。
// 所有字段均源自服务端认证上下文与数据库实时查询，绝不信任客户端入参。
type DataScope struct {
	UserId         string
	UserType       int16
	Roles          []string
	IsSuperAdmin   bool
	DeptId         int64
	AllowedDeptIDs []int64 // 空切片且 Unrestricted==true 表示不限部门；否则仅允许访问切片内的部门（本部门及全部下级部门）
	Unrestricted   bool
}

// scopeQuerier 同时兼容 *sqlx.DB 与 *sqlx.Tx。
type scopeQuerier interface {
	GetContext(ctx context.Context, dest any, query string, args ...any) error
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
}

// ResolveAdminScope 按服务端可信 TokenList 解析当前管理员的部门数据范围：
//   - superadmin：全量不受限；
//   - 所属部门 dept_id == 0（未挂在子部门下的全局管理员）：不受部门子树限制；
//   - 所属部门 dept_id > 0 的普通管理员：可见范围为本部门及其全部下级部门（通过 PostgreSQL WITH RECURSIVE CTE 实时展开，上限 32 层）。
func ResolveAdminScope(ctx context.Context, q scopeQuerier, pnctx *pncontext.PnContext) (*DataScope, error) {
	if pnctx == nil || pnctx.TokenList == nil {
		return nil, pncontext.NewError(Resp_code_loginFail10010, "未获取到认证上下文")
	}
	uid := pnctx.TokenList.GetUserId()
	scope := &DataScope{
		UserId:       uid,
		UserType:     pnctx.TokenList.GetUserType(),
		Roles:        slices.Clone(pnctx.TokenList.GetRoles()),
		IsSuperAdmin: pnctx.TokenList.GetUserType() == models.UserTypeAdmin && uid == SuperAdminUserID,
	}
	if scope.IsSuperAdmin {
		scope.Unrestricted = true
		return scope, nil
	}
	if q == nil {
		return nil, errors.New("数据库连接未初始化")
	}
	var deptID int64
	err := q.GetContext(ctx, &deptID, "SELECT dept_id FROM db_sys_admin WHERE user_id = $1 AND deleted_at IS NULL", uid)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, pncontext.NewError(Resp_code_authFail30002, "当前管理员账号不存在或已删除")
	}
	if err != nil {
		return nil, err
	}
	scope.DeptId = deptID
	if deptID <= 0 {
		scope.Unrestricted = true
		return scope, nil
	}

	var deptIDs []int64
	err = q.SelectContext(ctx, &deptIDs, `
		WITH RECURSIVE sub(id, depth) AS (
			SELECT id, 1 FROM db_sys_dept WHERE id = $1
			UNION ALL
			SELECT d.id, s.depth + 1
			FROM db_sys_dept d JOIN sub s ON d.parent_id = s.id
			WHERE s.depth < 32
		)
		SELECT DISTINCT id FROM sub`, deptID)
	if err != nil {
		return nil, err
	}
	if len(deptIDs) == 0 {
		deptIDs = []int64{deptID}
	}
	scope.AllowedDeptIDs = deptIDs
	return scope, nil
}

// ScopeDeptClause 生成带外层括号的部门隔离 WHERE 片段，并将安全数组参数写入 params["_scope_dept_ids"]。
// 返回值形如 ` AND ("dept_id" = ANY(:_scope_dept_ids))`，避免与周边 OR 条件产生运算符优先级短路。
func ScopeDeptClause(scope *DataScope, column string, params map[string]any) (string, error) {
	if scope == nil || scope.Unrestricted {
		return "", nil
	}
	quotedCol, err := QuoteIdent(column)
	if err != nil {
		return "", err
	}
	params["_scope_dept_ids"] = pg.Array(scope.AllowedDeptIDs)
	return " AND (" + quotedCol + " = ANY(:_scope_dept_ids))", nil
}

// CheckDeptInScope 校验目标部门是否落在当前操作者的数据权限范围内。
func CheckDeptInScope(scope *DataScope, targetDeptID int64) bool {
	if scope == nil {
		return false
	}
	if scope.Unrestricted || scope.IsSuperAdmin {
		return true
	}
	return slices.Contains(scope.AllowedDeptIDs, targetDeptID)
}

var (
	_ scopeQuerier = (*sqlx.DB)(nil)
	_ scopeQuerier = (*sqlx.Tx)(nil)
)
