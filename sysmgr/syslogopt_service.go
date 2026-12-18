package sysmgr

import (
	"fmt"
	"time"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/logutils"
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

// SysLogOptListItem 操作日志列表行（强类型零反射，附加前端表格 key，JSON 字段与既有接口完全一致）。
type SysLogOptListItem struct {
	Key uint64 `json:"key"`
	models.SysLogOpt
}

// ReadList 查询操作日志列表（分页），复用 utils.QueryPage 并在零反射下组装强类型列表项。
func (c *SysLogOptService) ReadList(pnctx *pncontext.PnContext, dataRoot *SysLogOptListRoot, params models.SysLogOptSearchParams) error {
	if pnctx.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}
	limit, _, normSize, normPage := models.NormalizePage(params.PageSize, params.CurrentPage, 100)
	dbParams := map[string]any{}

	strWhere := " WHERE 1=1"
	if params.UserType != 0 {
		dbParams["user_type"] = params.UserType
		strWhere += " AND user_type=@user_type"
	}
	if params.UserId != "" {
		dbParams["user_id"] = params.UserId
		strWhere += " AND user_id=@user_id"
	}
	if params.Type != "" {
		dbParams["type"] = params.Type
		strWhere += " AND type=@type"
	}
	if params.SKey != "" {
		dbParams["skey"] = utils.EscapeLikeParam(params.SKey)
		strWhere += ` AND (events LIKE @skey ESCAPE '\' OR page_path LIKE @skey ESCAPE '\' OR page_query LIKE @skey ESCAPE '\' OR page_form LIKE @skey ESCAPE '\' OR ip LIKE @skey ESCAPE '\')`
	}
	// 起止时间带着时区（见 SysLogOptSearchParams），解析为 time.Time 以全 QueryExecMode 兼容二进制编码
	if params.StartTime != "" {
		if t, perr := time.Parse(time.RFC3339, params.StartTime); perr == nil {
			dbParams["starttime"] = t
		} else {
			dbParams["starttime"] = params.StartTime
		}
		strWhere += " AND created_at>=@starttime"
	}
	if params.EndTime != "" {
		if t, perr := time.Parse(time.RFC3339, params.EndTime); perr == nil {
			dbParams["endtime"] = t
		} else {
			dbParams["endtime"] = params.EndTime
		}
		strWhere += " AND created_at<=@endtime"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()
	logutils.Flush(ctx)

	countSQL := "SELECT COUNT(*) FROM db_sys_logopt" + strWhere
	listSQL := `SELECT id, device_id, user_type, user_id, type, events, details,
page_path, page_query, page_form, ip, created_at FROM db_sys_logopt` + strWhere +
		" ORDER BY id DESC LIMIT @limit OFFSET @offset"
	page, err := utils.QueryPage[models.SysLogOpt](ctx, pnctx.DB, countSQL, listSQL, dbParams, utils.PageParams{
		CurrentPage: normPage,
		PageSize:    limit,
	})
	if err != nil {
		return err
	}
	dataRoot.Data.Total = page.Total
	dataRoot.Data.PageSize = normSize
	dataRoot.Data.CurrentPage = normPage
	dataRoot.Data.List = make([]SysLogOptListItem, len(page.List))
	for i := range page.List {
		dataRoot.Data.List[i] = SysLogOptListItem{
			Key:       page.List[i].Id,
			SysLogOpt: page.List[i],
		}
	}
	return nil
}

// Delete 批量物理删除操作日志，使用 ANY($1) 参数化数组替代动态 IN 拼接。
func (c *SysLogOptService) Delete(pnctx *pncontext.PnContext, ids []int64) (err error) {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.Exec(ctx, "DELETE FROM db_sys_logopt WHERE id = ANY($1)", database.Array(ids))
	return err
}

// Clear 清空操作日志（TRUNCATE，仅限超级管理员调用）
func (c *SysLogOptService) Clear(pnctx *pncontext.PnContext) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.Exec(ctx, `TRUNCATE TABLE "db_sys_logopt"`)
	return err
}
