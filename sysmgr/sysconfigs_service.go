package sysmgr

import (
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/pony5551/PnWind/core"
	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/core/pageservice"
	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

type SysConfigsService struct {
	pageservice.PageService
}

// SysConfigsListData 列表响应结构
type SysConfigsListData struct {
	List []models.SysConfigItem `json:"list"`
	models.PageData
}

// ReadList 查询配置列表（支持 sort 过滤、分页）；显式列名并复用 utils.QueryPage 泛型分页（total=0 短路列表查询）。
func (c *SysConfigsService) ReadList(pnctx *pncontext.PnContext, aParams models.SysConfigSearchParams) (data SysConfigsListData, err error) {
	limit, _ := aParams.Normalize(100)
	data.PageSize = aParams.PageSize
	data.CurrentPage = aParams.CurrentPage
	data.List = []models.SysConfigItem{}

	dbParams := map[string]any{}
	where := " WHERE 1=1"
	if aParams.Sort != "" {
		dbParams["sort"] = aParams.Sort
		where += " AND a.sort = @sort"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	countSQL := "SELECT count(*) FROM db_sys_config a" + where
	listSQL := "SELECT a.config_id, a.sort, a.key, a.value, a.remark, a.patrn, a.expansion FROM db_sys_config a" + where +
		" ORDER BY a.sort, a.config_id ASC LIMIT @limit OFFSET @offset"
	page, err := utils.QueryPage[models.SysConfig](ctx, pnctx.DB, countSQL, listSQL, dbParams, utils.PageParams{
		CurrentPage: aParams.CurrentPage,
		PageSize:    limit,
	})
	if err != nil {
		return
	}
	data.Total = page.Total
	data.PageSize = page.PageSize
	data.CurrentPage = page.CurrentPage
	data.List = make([]models.SysConfigItem, 0, len(page.List))
	for _, v := range page.List {
		data.List = append(data.List, models.SysConfigItem{
			ConfigId:  v.ConfigId,
			Sort:      v.Sort,
			Key:       v.Key,
			Value:     v.Value.String,
			Remark:    v.Remark.String,
			Patrn:     v.Patrn.String,
			Expansion: v.Expansion.String,
		})
	}
	return
}

// Insert 新增配置项（不允许新增 sort='sys' 的系统保留分组）。分组加键不能和已有的重复（唯一约束 db_sys_config_sort_key_key）
func (c *SysConfigsService) Insert(pnctx *pncontext.PnContext, form *models.SysConfigAddForm) (err error) {
	if strings.EqualFold(strings.TrimSpace(form.Sort), "sys") {
		return pncontext.NewError(utils.Resp_code_paramParsel20002, "不允许新增 sys 系统分组配置")
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	sqlStr := `INSERT INTO db_sys_config (sort, key, value, remark, patrn, expansion)
               VALUES (@sort, @key, @value, @remark, @patrn, @expansion)`
	_, err = pnctx.DB.Exec(ctx, sqlStr, pgx.NamedArgs{
		"sort":      form.Sort,
		"key":       form.Key,
		"value":     form.Value,
		"remark":    form.Remark,
		"patrn":     form.Patrn,
		"expansion": form.Expansion,
	})
	if err != nil {
		return utils.DupErr(err, map[string]string{"db_sys_config_sort_key_key": "这个分组里已经有这个键"})
	}
	c.refreshCache(pnctx)
	return nil
}

// Update 修改配置值（系统项 sort='sys' 也允许修改值），修改后立即刷新系统参数缓存保持与库一致。
func (c *SysConfigsService) Update(pnctx *pncontext.PnContext, form *models.SysConfigEditForm) (err error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	sqlStr := "UPDATE db_sys_config SET value = @value WHERE config_id = @id"
	_, err = pnctx.DB.Exec(ctx, sqlStr, pgx.NamedArgs{
		"value": form.Value,
		"id":    form.ConfigId,
	})
	if err == nil {
		c.refreshCache(pnctx)
	}
	return
}

// Delete 删除配置项（不允许删除 sort='sys' 的系统项），使用 ANY($1) 参数化数组替代动态 IN 拼接，删除后刷新系统参数缓存。
func (c *SysConfigsService) Delete(pnctx *pncontext.PnContext, ids []int64) (err error) {
	if len(ids) == 0 {
		return nil
	}
	ctx, cancel := pnctx.DBContext()
	defer cancel()
	_, err = pnctx.DB.Exec(ctx,
		"DELETE FROM db_sys_config WHERE config_id = ANY($1) AND sort <> 'sys'",
		database.Array(ids),
	)
	if err == nil {
		c.refreshCache(pnctx)
	}
	return
}

// refreshCache 写操作完成后同步刷新本机系统参数缓存，并经集群总线广播通知远端节点同步重载。
func (c *SysConfigsService) refreshCache(pnctx *pncontext.PnContext) {
	if pnctx != nil && pnctx.DB != nil && core.GConfig != nil && core.GConfig.SysConfigCache != nil {
		if err := utils.LoadSysConfig(pnctx.DB, core.GConfig.SysConfigCache); err == nil {
			utils.BroadcastSysConfigReload(pnctx.Ctx.Context())
		}
	}
}
