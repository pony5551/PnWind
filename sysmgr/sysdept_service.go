package sysmgr

import (
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/core/util"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
	pg "github.com/lib/pq"
)

// SysDeptService 部门业务服务层
type SysDeptService struct {
	pageservice.PageService
}

// ReadAll 查询部门列表（全量，前端自行处理树结构）
// 支持按 name 模糊搜索、按 status 精确过滤；不分页，加 LIMIT 10000 兜底防异常大表 OOM。
func (c *SysDeptService) ReadAll(pnctx *pncontext.PnContext, list *[]models.SysDept, params models.SysDeptSearchParams) error {
	if pnctx.DB == nil {
		return nil
	}
	dbParams := map[string]any{}
	strWhere := " WHERE 1=1"
	if params.Name != "" {
		dbParams["name"] = utils.EscapeLikeParam(params.Name)
		strWhere += ` AND name LIKE :name ESCAPE '\'`
	}
	if params.Status != "" {
		dbParams["status"] = params.Status
		strWhere += " AND status=:status"
	}
	strSQL := "SELECT * FROM db_sys_dept" + strWhere + " ORDER BY sort ASC, id ASC LIMIT 10000"

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	rows, err := pnctx.DB.NamedQueryContext(ctx, strSQL, dbParams)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var v models.SysDept
		if err = rows.StructScan(&v); err != nil {
			return err
		}
		*list = append(*list, v)
	}
	return rows.Err()
}

// Insert 新增部门
func (c *SysDeptService) Insert(pnctx *pncontext.PnContext, dataForm *models.SysDeptForm) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	sqlStr := `INSERT INTO db_sys_dept
		(parent_id, name, principal, phone, email, sort, status, remark, created_at)
		VALUES (:parent_id, :name, :principal, :phone, :email, :sort, :status, :remark, :created_at)`
	dbParams := util.StructToMap(*dataForm, "db")
	_, err = pnctx.DB.NamedExecContext(ctx, sqlStr, dbParams)
	return c.dupErr(err)
}

// dupErr 部门名称和别的部门重复时，换成说得出原因的提示；别的错误原样返回
func (c *SysDeptService) dupErr(err error) error {
	return utils.DupErr(err, map[string]string{"db_sys_dept_name_key": "部门名称已存在"})
}

// Update 修改部门；在事务内先检测上级部门是否形成自环或祖先环路，避免破坏树结构。
func (c *SysDeptService) Update(pnctx *pncontext.PnContext, dataForm *models.SysDeptForm) error {
	return pnctx.Tx(func(tx *sqlx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()

		if err := utils.CheckNoTreeCycle(ctx, tx, "db_sys_dept", dataForm.Id, dataForm.ParentId); err != nil {
			return err
		}
		sqlStr := `UPDATE db_sys_dept SET
			parent_id=:parent_id, name=:name, principal=:principal,
			phone=:phone, email=:email, sort=:sort, status=:status, remark=:remark
			WHERE id=:id`
		dbParams := util.StructToMap(*dataForm, "db")
		_, err := tx.NamedExecContext(ctx, sqlStr, dbParams)
		return c.dupErr(err)
	})
}

// Delete 批量删除部门，使用 ANY($1) 参数化数组替代动态 IN 拼接。
func (c *SysDeptService) Delete(pnctx *pncontext.PnContext, ids []int64) (err error) {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.ExecContext(ctx, "DELETE FROM db_sys_dept WHERE id = ANY($1)", pg.Array(ids))
	return err
}
