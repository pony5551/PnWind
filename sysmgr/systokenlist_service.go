package sysmgr

import (
	"fmt"

	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// SysTokenListService Token列表业务服务层
type SysTokenListService struct {
	pageservice.PageService
}

// SysTokenListListData Token列表分页数据
type SysTokenListListData struct {
	List []SysTokenListListItem `json:"list"`
	models.PageData
}

// SysTokenListListRoot Token列表响应根结构
type SysTokenListListRoot struct {
	Data SysTokenListListData
}

type SysTokenListListItem map[string]interface{}

// ReadList 查询Token列表（分页），接收强类型 *SysTokenListListRoot 并完整向上传播错误。
func (c *SysTokenListService) ReadList(pnctx *pncontext.PnContext, dataRoot *SysTokenListListRoot, params models.SysTokenListSearchParams) error {
	if pnctx.DB == nil {
		return fmt.Errorf("数据库连接未初始化")
	}
	limit, offset, normSize, normPage := models.NormalizePage(params.PageSize, params.CurrentPage, models.DefaultPageSize)
	dbParams := map[string]any{
		"pageSize": limit,
		"offset":   offset,
	}

	strWhere := " WHERE (1=1)"
	if params.UserId != "" {
		dbParams["user_id"] = params.UserId
		strWhere += " AND user_id=:user_id"
	}
	if params.UserType > 0 {
		dbParams["user_type"] = params.UserType
		strWhere += " AND user_type=:user_type"
	}
	if params.Ip != "" {
		dbParams["ip"] = utils.EscapeLikeParam(params.Ip)
		strWhere += ` AND ip LIKE :ip ESCAPE '\'`
	}
	// 起止时间带着时区（见 SysTokenListSearchParams），和带时区的 created_at 比的是同一个时刻
	if params.StartTime != "" {
		dbParams["starttime"] = params.StartTime
		strWhere += " AND created_at >= :starttime"
	}
	if params.EndTime != "" {
		dbParams["endtime"] = params.EndTime
		strWhere += " AND created_at <= :endtime"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	strSQL1 := "SELECT COUNT(*) FROM db_sys_tokenlist" + strWhere
	total, err := utils.NamedCount(ctx, pnctx.DB, strSQL1, dbParams)
	if err != nil {
		return err
	}
	dataRoot.Data.Total = total

	strSQL := "SELECT id, token_id, user_type, user_id, ip, created_at, updated_at FROM db_sys_tokenlist" +
		strWhere +
		" ORDER BY id DESC LIMIT :pageSize OFFSET :offset"
	rows, err := pnctx.DB.NamedQueryContext(ctx, strSQL, dbParams)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		v := models.SysTokenListRow{}
		if err = rows.StructScan(&v); err != nil {
			return err
		}
		mn := SysTokenListListItem{}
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

// Delete 批量强制下线（删除Token记录并立即断开在线 WebSocket 会话），使用 ANY($1) 参数化数组。
func (c *SysTokenListService) Delete(pnctx *pncontext.PnContext, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	kicked, err := utils.DropTokensByTokenRowIDs(ctx, pnctx.DB, ids...)
	if err != nil {
		return err
	}
	utils.NotifyKickUsers(kicked)
	return nil
}
