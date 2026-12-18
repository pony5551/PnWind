package sysmgr

import (
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// SysDeptService 部门业务服务层
type SysDeptService struct {
	pageservice.PageService
}

// ReadAll 查询部门列表（全量，前端自行处理树结构），结合服务端可信 DataScope 实施部门子树可见范围过滤。
// 支持按 name 模糊搜索、按 status 精确过滤；不分页，加 LIMIT 10000 兜底防异常大表 OOM。
func (c *SysDeptService) ReadAll(pnctx *pncontext.PnContext, list *[]models.SysDept, params models.SysDeptSearchParams) error {
	if pnctx.DB == nil {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	scope, err := utils.ResolveAdminScope(ctx, pnctx.DB, pnctx)
	if err != nil {
		return err
	}

	dbParams := map[string]any{}
	strWhere := " WHERE 1=1"
	scopeClause, err := utils.ScopeDeptClause(scope, "id", dbParams)
	if err != nil {
		return err
	}
	strWhere += scopeClause

	if params.Name != "" {
		dbParams["name"] = utils.EscapeLikeParam(params.Name)
		strWhere += ` AND name LIKE @name ESCAPE '\'`
	}
	if params.Status != "" {
		if sv, perr := strconv.Atoi(params.Status); perr == nil {
			dbParams["status"] = sv
		} else {
			dbParams["status"] = params.Status
		}
		strWhere += " AND status=@status"
	}
	strSQL := "SELECT id, parent_id, name, principal, phone, email, sort, status, remark, created_at FROM db_sys_dept" +
		strWhere + " ORDER BY sort ASC, id ASC LIMIT 10000"

	rows, err := database.Select[models.SysDept](ctx, pnctx.DB, strSQL, pgx.NamedArgs(dbParams))
	if err != nil {
		return err
	}
	*list = append(*list, rows...)
	return nil
}

// Insert 新增部门；校验上级部门处于当前操作者的 DataScope 内（非全局管理员不可在范围外或顶级 parent_id=0 下建部门）。
func (c *SysDeptService) Insert(pnctx *pncontext.PnContext, dataForm *models.SysDeptForm) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	scope, err := utils.ResolveAdminScope(ctx, pnctx.DB, pnctx)
	if err != nil {
		return err
	}
	if !utils.CheckDeptInScope(scope, dataForm.ParentId) {
		return pncontext.NewError(utils.Resp_code_authFail30002, "无权在超出自身部门范围的上级部门下新增部门")
	}

	sqlStr := `INSERT INTO db_sys_dept
		(parent_id, name, principal, phone, email, sort, status, remark, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`
	_, err = pnctx.DB.Exec(ctx, sqlStr,
		dataForm.ParentId, dataForm.Name, dataForm.Principal,
		dataForm.Phone, dataForm.Email, dataForm.Sort,
		dataForm.Status, dataForm.Remark, dataForm.CreatedAt,
	)
	if err == nil {
		utils.InvalidateDeptScopeCache(ctx)
	}
	return c.dupErr(err)
}

// dupErr 部门名称和别的部门重复时，换成说得出原因的提示；别的错误原样返回
func (c *SysDeptService) dupErr(err error) error {
	return utils.DupErr(err, map[string]string{"db_sys_dept_name_key": "部门名称已存在"})
}

// validateDeptUpdateScope 校验部门修改操作的 DataScope 边界：
//   - 目标部门必须落在自身可见范围内；
//   - 若非全局管理员尝试变更 parent_id（迁移部门层级），禁止移动自身所属根部门，且目标新上级必须处于自身可见范围内；
//   - 若未改动 parent_id（例如仅修改本部门备注/联系方式），允许保留原本指向更上层父节点的 parent_id。
func validateDeptUpdateScope(scope *utils.DataScope, targetID, curParentID, newParentID int64) error {
	if !utils.CheckDeptInScope(scope, targetID) {
		return pncontext.NewError(utils.Resp_code_authFail30002, "无权修改超出自身部门范围的部门")
	}
	if scope != nil && !scope.Unrestricted && newParentID != curParentID {
		if targetID == scope.DeptId || !utils.CheckDeptInScope(scope, newParentID) {
			return pncontext.NewError(utils.Resp_code_authFail30002, "无权将部门调整至超出自身部门范围的上级部门")
		}
	}
	return nil
}

// Update 修改部门；在事务内行锁目标记录、校验 DataScope 边界与树环路，避免越权或破坏部门树结构。
func (c *SysDeptService) Update(pnctx *pncontext.PnContext, dataForm *models.SysDeptForm) error {
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		curParentID, err := database.GetScalar[int64](ctx, tx, "SELECT parent_id FROM db_sys_dept WHERE id=$1 FOR UPDATE", dataForm.Id)
		if err != nil {
			if database.IsNoRows(err) {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "部门不存在")
			}
			return err
		}
		if err := validateDeptUpdateScope(scope, dataForm.Id, curParentID, dataForm.ParentId); err != nil {
			return err
		}
		if err := utils.CheckNoTreeCycle(ctx, tx, "db_sys_dept", dataForm.Id, dataForm.ParentId); err != nil {
			return err
		}
		sqlStr := `UPDATE db_sys_dept SET
			parent_id=$1, name=$2, principal=$3,
			phone=$4, email=$5, sort=$6, status=$7, remark=$8
			WHERE id=$9`
		_, err = tx.Exec(ctx, sqlStr,
			dataForm.ParentId, dataForm.Name, dataForm.Principal,
			dataForm.Phone, dataForm.Email, dataForm.Sort,
			dataForm.Status, dataForm.Remark, dataForm.Id,
		)
		return c.dupErr(err)
	})
	if err == nil {
		utils.InvalidateDeptScopeCache()
	}
	return err
}

// Delete 批量删除部门：在事务内校验 DataScope 范围、禁止删除仍挂有未同步删除下级部门或活跃管理员的部门（防孤儿数据），使用 ANY($1) 参数化数组。
func (c *SysDeptService) Delete(pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		scope, err := utils.ResolveAdminScope(ctx, tx, pnctx)
		if err != nil {
			return err
		}
		if !scope.Unrestricted {
			for _, id := range ids {
				if !utils.CheckDeptInScope(scope, id) {
					return pncontext.NewError(utils.Resp_code_authFail30002, "无权删除超出自身部门范围的部门")
				}
				if id == scope.DeptId {
					return pncontext.NewError(utils.Resp_code_authFail30002, "不能删除自身所属根部门")
				}
			}
		}

		// 先对目标部门加行锁，防止并发挂载子部门或管理员产生竞态孤儿
		if _, err := database.SelectScalar[int64](ctx, tx, "SELECT id FROM db_sys_dept WHERE id = ANY($1) FOR UPDATE", database.Array(ids)); err != nil {
			return err
		}

		hasChildren, err := database.GetScalar[bool](ctx, tx,
			"SELECT EXISTS(SELECT 1 FROM db_sys_dept WHERE parent_id = ANY($1) AND NOT (id = ANY($1)))",
			database.Array(ids))
		if err != nil {
			return err
		}
		if hasChildren {
			return pncontext.NewError(utils.Resp_code_OptFail90002, "所选部门仍存在下级部门，请先删除或迁移下级部门")
		}

		hasAdmins, err := database.GetScalar[bool](ctx, tx,
			"SELECT EXISTS(SELECT 1 FROM db_sys_admin WHERE deleted_at IS NULL AND dept_id = ANY($1))",
			database.Array(ids))
		if err != nil {
			return err
		}
		if hasAdmins {
			return pncontext.NewError(utils.Resp_code_OptFail90002, "所选部门下仍存在管理员账号，请先调整其归属部门")
		}

		_, err = tx.Exec(ctx, "DELETE FROM db_sys_dept WHERE id = ANY($1)", database.Array(ids))
		return err
	})
	if err == nil {
		utils.InvalidateDeptScopeCache()
	}
	return err
}
