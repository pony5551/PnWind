package sysmgr

import (
	"fmt"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// SysLogOptService 操作日志业务服务层
type SysLogOptService struct {
	pageservice.PageService
}

// SysLogOptListData 操作日志列表分页数据
type SysLogOptListData struct {
	List []SysLogOptListItem `json:"list"`
	models.PageData
}

// SysLogOptListRoot 操作日志列表响应根结构
type SysLogOptListRoot struct {
	Data SysLogOptListData
}

type SysLogOptListItem map[string]interface{}

// ReadList 查询操作日志列表（分页），接收强类型 *SysLogOptListRoot 并返回全部查询/扫描错误。
func (c *SysLogOptService) ReadList(pnctx *pncontext.PnContext, dataRoot *SysLogOptListRoot, params models.SysLogOptSearchParams) error {
	if pnctx.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}
	limit, offset, normSize, normPage := models.NormalizePage(params.PageSize, params.CurrentPage, 100)
	dbParams := map[string]any{
		"pageSize": limit,
		"offset":   offset,
	}

	strWhere := " WHERE 1=1"
	if params.UserType != 0 {
		dbParams["user_type"] = params.UserType
		strWhere += " AND user_type=:user_type"
	}
	if params.UserId != "" {
		dbParams["user_id"] = params.UserId
		strWhere += " AND user_id=:user_id"
	}
	if params.Type != "" {
		dbParams["type"] = params.Type
		strWhere += " AND type=:type"
	}
	if params.SKey != "" {
		dbParams["skey"] = utils.EscapeLikeParam(params.SKey)
		strWhere += ` AND (events LIKE :skey ESCAPE '\' OR page_path LIKE :skey ESCAPE '\' OR page_query LIKE :skey ESCAPE '\' OR page_form LIKE :skey ESCAPE '\' OR ip LIKE :skey ESCAPE '\')`
	}
	// 起止时间带着时区（见 SysLogOptSearchParams），和带时区的 created_at 比的是同一个时刻
	if params.StartTime != "" {
		dbParams["starttime"] = params.StartTime
		strWhere += " AND created_at>=:starttime"
	}
	if params.EndTime != "" {
		dbParams["endtime"] = params.EndTime
		strWhere += " AND created_at<=:endtime"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	// 查询总数
	strSQL1 := "SELECT COUNT(*) FROM db_sys_logopt" + strWhere
	total, err := utils.NamedCount(ctx, pnctx.DB, strSQL1, dbParams)
	if err != nil {
		return err
	}
	dataRoot.Data.Total = total

	// 查询列表
	strSQL := `SELECT id, device_id, user_type, user_id, type, events, details,
page_path, page_query, page_form, ip, created_at FROM db_sys_logopt` + strWhere +
		" ORDER BY id DESC LIMIT :pageSize OFFSET :offset"
	rows, err := pnctx.DB.NamedQueryContext(ctx, strSQL, dbParams)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		v := models.SysLogOpt{}
		if err = rows.StructScan(&v); err != nil {
			return err
		}
		mn := SysLogOptListItem{}
		mn["key"] = v.Id
		utils.DbStructToMap(mn, &v, "db")
		dataRoot.Data.List = append(dataRoot.Data.List, mn)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	dataRoot.Data.PageSize = normSize
	dataRoot.Data.CurrentPage = normPage
	return nil
}

// Delete 批量物理删除操作日志，使用 ANY($1) 参数化数组替代动态 IN 拼接。
func (c *SysLogOptService) Delete(pnctx *pncontext.PnContext, ids []int64) (err error) {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.ExecContext(ctx, "DELETE FROM db_sys_logopt WHERE id = ANY($1)", database.Array(ids))
	return err
}

// Clear 清空操作日志（TRUNCATE，仅限超级管理员调用）
func (c *SysLogOptService) Clear(pnctx *pncontext.PnContext) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.ExecContext(ctx, `TRUNCATE TABLE "db_sys_logopt"`)
	return err
}
