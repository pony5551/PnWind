// 文件职责：系统树形表（db_sys_menus / db_sys_dept / db_sys_role）的深度上限常量与祖先环路校验工具。
// 并发安全：纯无状态只读查询，可在事务内与事务外并发调用。
package utils

import (
	"context"
	"fmt"

	"github.com/pony5551/PnWind/core/pncontext"
)

const (
	// MaxTreeDepth 内存组装菜单树的最大允许深度，防止异常数据或人工改库制造超深链路触发栈溢出。
	MaxTreeDepth = 16
	// MaxTreeCTE 写时递归 CTE 向上回溯祖先链的最大步数，防止库中已存在环路时查询不终止。
	MaxTreeCTE = 32
)

// TreeQuerier 兼容 *sqlx.DB 与 *sqlx.Tx，供树表环路检测在事务内外复用。
type TreeQuerier interface {
	GetContext(ctx context.Context, dest any, query string, args ...any) error
}

// CheckNoTreeCycle 检查将节点 id 的上级改为 newParentID 是否构成自环或祖先环路。
// 仅允许白名单系统树表（db_sys_menus / db_sys_dept / db_sys_role），经 PostgreSQL WITH RECURSIVE CTE
// 一次性向上回溯 newParentID 的所有祖先；若包含 id 则返回参数错误（-20002）。
func CheckNoTreeCycle(ctx context.Context, q TreeQuerier, table string, id, newParentID int64) error {
	if newParentID <= 0 {
		return nil
	}
	if newParentID == id {
		return pncontext.NewError(Resp_code_paramParsel20002, "上级节点不能是自身")
	}
	var sqlStr string
	switch table {
	case "db_sys_menus":
		sqlStr = `WITH RECURSIVE anc(id, parent_id, depth) AS (
			SELECT id, parent_id, 1 FROM db_sys_menus WHERE id = $1
			UNION ALL
			SELECT m.id, m.parent_id, a.depth + 1
			FROM db_sys_menus m JOIN anc a ON m.id = a.parent_id
			WHERE a.depth < $3
		)
		SELECT EXISTS (SELECT 1 FROM anc WHERE id = $2)`
	case "db_sys_dept":
		sqlStr = `WITH RECURSIVE anc(id, parent_id, depth) AS (
			SELECT id, parent_id, 1 FROM db_sys_dept WHERE id = $1
			UNION ALL
			SELECT m.id, m.parent_id, a.depth + 1
			FROM db_sys_dept m JOIN anc a ON m.id = a.parent_id
			WHERE a.depth < $3
		)
		SELECT EXISTS (SELECT 1 FROM anc WHERE id = $2)`
	case "db_sys_role":
		sqlStr = `WITH RECURSIVE anc(id, parent_id, depth) AS (
			SELECT id, parent_id, 1 FROM db_sys_role WHERE id = $1
			UNION ALL
			SELECT m.id, m.parent_id, a.depth + 1
			FROM db_sys_role m JOIN anc a ON m.id = a.parent_id
			WHERE a.depth < $3
		)
		SELECT EXISTS (SELECT 1 FROM anc WHERE id = $2)`
	default:
		return fmt.Errorf("不支持的树表名: %s", table)
	}
	var hasCycle bool
	if err := q.GetContext(ctx, &hasCycle, sqlStr, newParentID, id, MaxTreeCTE); err != nil {
		return err
	}
	if hasCycle {
		return pncontext.NewError(Resp_code_paramParsel20002, "上级节点不能是自身或其下级节点")
	}
	return nil
}
