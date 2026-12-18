package sysmgr

import (
	"database/sql"
	"errors"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
)

type SysRoleService struct {
	pageservice.PageService
}

// SysRoleMenuSet 角色菜单集合（用于 menusetget / menusetsave）
type SysRoleMenuSet struct {
	MenuSet database.StringArray `db:"menuset" json:"menuset"`
}

// MenuSetGet 获取角色已配置的菜单集合（强类型参数消除裸类型断言）。
func (c *SysRoleService) MenuSetGet(pnctx *pncontext.PnContext, dataForm *models.DataIdForm, out *SysRoleMenuSet) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	var role models.SysRole
	if err = pnctx.DB.GetContext(ctx, &role, "select * from db_sys_role where id=$1", dataForm.Id); err != nil {
		return
	}
	if out != nil {
		out.MenuSet = role.MenuSet
	}
	return
}

// MenuSetSave 保存角色菜单权限配置。menuset 是空数组就是清空这个角色的全部权限。
// 事务内校验 RBAC 权限子集约束与目标角色可编辑性，并立即吊销持有该角色的在线令牌与 WS 会话使权限变更秒级生效。
func (c *SysRoleService) MenuSetSave(pnctx *pncontext.PnContext, dataForm *models.SysRole_MenuSetSaveForm) error {
	var kicked []string
	err := pnctx.Tx(func(tx *sqlx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := utils.EnsureRoleMenuAssignable(ctx, tx, pnctx, dataForm.Id, []string(dataForm.MenuSet)); err != nil {
			return err
		}
		dbParams := util.StructToMap(*dataForm, "db")
		if _, err := tx.NamedExecContext(ctx, "UPDATE db_sys_role set menuset=:menuset where id=:id;", dbParams); err != nil {
			return err
		}
		var err error
		kicked, err = utils.DropTokensByRoleIDs(ctx, tx, dataForm.Id)
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	hooks.Default.EmitRoleChanged(hooks.RoleEvent{RoleIDs: []int64{dataForm.Id}, Action: "menuset"})
	return nil
}

// ReadAll 查询所有角色（全量，不分页，前端自行处理树结构），附带 LIMIT 10000 兜底防异常大表 OOM。
func (c *SysRoleService) ReadAll(pnctx *pncontext.PnContext, list *[]models.SysRole, params models.SysRoleSearchParams) error {
	if pnctx.DB == nil {
		return nil
	}
	dbParams := map[string]any{}
	strWhere := " WHERE 1=1"
	if params.Name != "" {
		dbParams["name"] = utils.EscapeLikeParam(params.Name)
		strWhere += ` AND name LIKE :name ESCAPE '\'`
	}
	if params.Code != "" {
		dbParams["code"] = utils.EscapeLikeParam(params.Code)
		strWhere += ` AND code LIKE :code ESCAPE '\'`
	}
	if params.Status != "" {
		dbParams["status"] = params.Status
		strWhere += " AND status=:status"
	}
	strSQL := "SELECT * FROM db_sys_role" + strWhere + " ORDER BY parent_id ASC, sort ASC, id ASC LIMIT 10000"

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	rows, err := pnctx.DB.NamedQueryContext(ctx, strSQL, dbParams)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v models.SysRole
		if err = rows.StructScan(&v); err != nil {
			return err
		}
		*list = append(*list, v)
	}
	return rows.Err()
}

// Insert 新增角色。创建时间 created_at 由表上的默认值填
func (c *SysRoleService) Insert(pnctx *pncontext.PnContext, dataForm *models.SysRoleForm) (err error) {
	if !utils.IsSuperAdmin(pnctx) && dataForm.Code == utils.SuperAdminRoleCode {
		return pncontext.NewError(utils.Resp_code_authFail30002, "无权创建超级管理员角色编码")
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	dbParams := util.StructToMap(*dataForm, "db")
	sqlStr := `
INSERT INTO db_sys_role (parent_id, name, code, sort, status, remark)
VALUES (:parent_id, :name, :code, :sort, :status, :remark);`
	_, err = pnctx.DB.NamedExecContext(ctx, sqlStr, dbParams)
	return c.dupErr(err)
}

// dupErr 角色编码和别的角色重复时，换成说得出原因的提示；别的错误原样返回
func (c *SysRoleService) dupErr(err error) error {
	return utils.DupErr(err, map[string]string{"db_sys_role_code_key": "角色编码已存在"})
}

// Update 修改角色：只改已有的角色，id 不存在回"角色不存在"，不会新增。
// 创建时间、菜单权限不动；备注传空串表示不改，库里原来的备注留着（GenerateUpsertSQL/BuildUpsertSQL 生成语句时，值是空串的文本列不进语句）。
// 事务内行锁确认存在 + RBAC 保护 + 防树环路校验；当角色被停用或编码变更时，立即吊销持有原角色编码的在线令牌与 WS 会话。
func (c *SysRoleService) Update(pnctx *pncontext.PnContext, dataForm *models.SysRoleForm) error {
	var kicked []string
	err := pnctx.Tx(func(tx *sqlx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		type roleSnap struct {
			Id     int64  `db:"id"`
			Code   string `db:"code"`
			Status int16  `db:"status"`
		}
		var cur roleSnap
		if err := tx.GetContext(ctx, &cur, "SELECT id, code, status FROM db_sys_role WHERE id=$1 FOR UPDATE", dataForm.Id); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return pncontext.NewError(utils.Resp_code_paramParsel20002, "角色不存在")
			}
			return err
		}
		if cur.Code == utils.SuperAdminRoleCode && (dataForm.Status != 1 || dataForm.Code != utils.SuperAdminRoleCode) {
			return pncontext.NewError(utils.Resp_code_authFail30002, "超级管理员角色不能停用或修改编码")
		}
		if err := utils.EnsureRoleEditable(ctx, tx, pnctx, dataForm.Id); err != nil {
			return err
		}
		if !utils.IsSuperAdmin(pnctx) && dataForm.Code == utils.SuperAdminRoleCode {
			return pncontext.NewError(utils.Resp_code_authFail30002, "无权使用超级管理员角色编码")
		}
		if err := utils.CheckNoTreeCycle(ctx, tx, "db_sys_role", dataForm.Id, dataForm.ParentId); err != nil {
			return err
		}

		dbParams := util.StructToMap(*dataForm, "db")
		fields := []string{"id", "parent_id", "name", "code", "sort", "status", "remark", "created_at"}
		strSQL, err := utils.BuildUpsertSQL("db_sys_role", fields, dbParams,
			[]string{"id"}, []string{"created_at"}, []string{})
		if err != nil {
			return err
		}
		if _, err := tx.NamedExecContext(ctx, strSQL, dbParams); err != nil {
			return c.dupErr(err)
		}
		if dataForm.Status != 1 || dataForm.Code != cur.Code {
			kicked, err = utils.DropTokensByRoleCode(ctx, tx, cur.Code)
			return err
		}
		return nil
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	hooks.Default.EmitRoleChanged(hooks.RoleEvent{RoleIDs: []int64{dataForm.Id}, RoleCode: dataForm.Code, Action: "updated"})
	return nil
}

// Delete 批量删除角色：校验 RBAC 保护并在同一事务内吊销关联在线令牌与 WS 会话，使用 ANY($1) 参数化数组。
func (c *SysRoleService) Delete(pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	var kicked []string
	err := pnctx.Tx(func(tx *sqlx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		var hasRootRole bool
		if err := tx.GetContext(ctx, &hasRootRole, "SELECT EXISTS(SELECT 1 FROM db_sys_role WHERE id = ANY($1) AND parent_id = 0)", database.Array(ids)); err != nil {
			return err
		}
		if hasRootRole {
			return pncontext.NewError(utils.Resp_code_authFail30002, "系统内置角色分组受保护，不能删除")
		}
		var hasSuperRole bool
		if err := tx.GetContext(ctx, &hasSuperRole, "SELECT EXISTS(SELECT 1 FROM db_sys_role WHERE id = ANY($1) AND code = $2)", database.Array(ids), utils.SuperAdminRoleCode); err != nil {
			return err
		}
		if hasSuperRole {
			return pncontext.NewError(utils.Resp_code_authFail30002, "超级管理员角色受保护，不能删除")
		}
		var hasChild bool
		if err := tx.GetContext(ctx, &hasChild, "SELECT EXISTS(SELECT 1 FROM db_sys_role WHERE parent_id = ANY($1))", database.Array(ids)); err != nil {
			return err
		}
		if hasChild {
			return pncontext.NewError(utils.Resp_code_OptFail90002, "请先删除该角色下的子角色")
		}
		if err := utils.EnsureRoleEditable(ctx, tx, pnctx, ids...); err != nil {
			return err
		}
		var err error
		kicked, err = utils.DropTokensByRoleIDs(ctx, tx, ids...)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, "delete from db_sys_role where id = any($1)", database.Array(ids))
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	hooks.Default.EmitRoleChanged(hooks.RoleEvent{RoleIDs: ids, Action: "deleted"})
	return nil
}
