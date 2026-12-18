package sysmgr

import (
	"strconv"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/hooks"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

type SysRoleService struct {
	pageservice.PageService
}

// SysRoleMenuSet 角色菜单集合（用于 menusetget / menusetsave）
type SysRoleMenuSet struct {
	MenuSet database.StringArray `db:"menuset" json:"menuset"`
}

// MenuSetGet 获取角色已配置的菜单集合（显式仅查询 menuset 列，零 SELECT *）。
func (c *SysRoleService) MenuSetGet(pnctx *pncontext.PnContext, dataForm *models.DataIdForm, out *SysRoleMenuSet) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	role, err := database.Get[SysRoleMenuSet](ctx, pnctx.DB, "SELECT menuset FROM db_sys_role WHERE id=$1", dataForm.Id)
	if err != nil {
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
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := utils.EnsureRoleMenuAssignable(ctx, tx, pnctx, dataForm.Id, dataForm.MenuSet); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE db_sys_role set menuset=$1 where id=$2", database.Array(dataForm.MenuSet), dataForm.Id); err != nil {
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
		strWhere += ` AND name LIKE @name ESCAPE '\'`
	}
	if params.Code != "" {
		dbParams["code"] = utils.EscapeLikeParam(params.Code)
		strWhere += ` AND code LIKE @code ESCAPE '\'`
	}
	if params.Status != "" {
		if sv, perr := strconv.Atoi(params.Status); perr == nil {
			dbParams["status"] = sv
		} else {
			dbParams["status"] = params.Status
		}
		strWhere += " AND status=@status"
	}
	strSQL := "SELECT id, parent_id, name, code, sort, status, remark, menuset, created_at FROM db_sys_role" +
		strWhere + " ORDER BY parent_id ASC, sort ASC, id ASC LIMIT 10000"

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	rows, err := database.Select[models.SysRole](ctx, pnctx.DB, strSQL, pgx.NamedArgs(dbParams))
	if err != nil {
		return err
	}
	*list = append(*list, rows...)
	return nil
}

// Insert 新增角色。创建时间 created_at 由表上的默认值填；零反射直接走位置参数。
func (c *SysRoleService) Insert(pnctx *pncontext.PnContext, dataForm *models.SysRoleForm) (err error) {
	if !utils.IsSuperAdmin(pnctx) && dataForm.Code == utils.SuperAdminRoleCode {
		return pncontext.NewError(utils.Resp_code_authFail30002, "无权创建超级管理员角色编码")
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	sqlStr := `INSERT INTO db_sys_role (parent_id, name, code, sort, status, remark)
		VALUES ($1, $2, $3, $4, $5, $6)`
	_, err = pnctx.DB.Exec(ctx, sqlStr,
		dataForm.ParentId, dataForm.Name, dataForm.Code,
		dataForm.Sort, dataForm.Status, dataForm.Remark,
	)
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
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		type roleSnap struct {
			Id     int64  `db:"id"`
			Code   string `db:"code"`
			Status int16  `db:"status"`
		}
		cur, err := database.Get[roleSnap](ctx, tx, "SELECT id, code, status FROM db_sys_role WHERE id=$1 FOR UPDATE", dataForm.Id)
		if err != nil {
			if database.IsNoRows(err) {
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

		// 零反射显式 UPDATE：创建时间、菜单权限不动；remark 为空串时保留原值（与原 BuildUpsertSQL 语义一致）。
		sqlStr := `UPDATE db_sys_role SET
			parent_id=$1, name=$2, code=$3, sort=$4, status=$5,
			remark=CASE WHEN $6 <> '' THEN $6 ELSE remark END
			WHERE id=$7`
		if _, err := tx.Exec(ctx, sqlStr,
			dataForm.ParentId, dataForm.Name, dataForm.Code,
			dataForm.Sort, dataForm.Status, dataForm.Remark,
			dataForm.Id,
		); err != nil {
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
	err := pnctx.Tx(func(tx pgx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		hasRootRole, err := database.GetScalar[bool](ctx, tx, "SELECT EXISTS(SELECT 1 FROM db_sys_role WHERE id = ANY($1) AND parent_id = 0)", database.Array(ids))
		if err != nil {
			return err
		}
		if hasRootRole {
			return pncontext.NewError(utils.Resp_code_authFail30002, "系统内置角色分组受保护，不能删除")
		}
		hasSuperRole, err := database.GetScalar[bool](ctx, tx, "SELECT EXISTS(SELECT 1 FROM db_sys_role WHERE id = ANY($1) AND code = $2)", database.Array(ids), utils.SuperAdminRoleCode)
		if err != nil {
			return err
		}
		if hasSuperRole {
			return pncontext.NewError(utils.Resp_code_authFail30002, "超级管理员角色受保护，不能删除")
		}
		hasChild, err := database.GetScalar[bool](ctx, tx, "SELECT EXISTS(SELECT 1 FROM db_sys_role WHERE parent_id = ANY($1))", database.Array(ids))
		if err != nil {
			return err
		}
		if hasChild {
			return pncontext.NewError(utils.Resp_code_OptFail90002, "请先删除该角色下的子角色")
		}
		if err := utils.EnsureRoleEditable(ctx, tx, pnctx, ids...); err != nil {
			return err
		}
		kicked, err = utils.DropTokensByRoleIDs(ctx, tx, ids...)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, "delete from db_sys_role where id = any($1)", database.Array(ids))
		return err
	})
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	hooks.Default.EmitRoleChanged(hooks.RoleEvent{RoleIDs: ids, Action: "deleted"})
	return nil
}
