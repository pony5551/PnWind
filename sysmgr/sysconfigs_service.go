package sysmgr

import (
	"strings"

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

// ReadList 查询配置列表（支持 sort 过滤、分页）；完整检查 rows.StructScan 与 rows.Err() 不丢行、不吞错。
func (c *SysConfigsService) ReadList(pnctx *pncontext.PnContext, aParams models.SysConfigSearchParams) (data SysConfigsListData, err error) {
	limit, offset := aParams.Normalize(100)
	data.PageSize = aParams.PageSize
	data.CurrentPage = aParams.CurrentPage
	data.List = []models.SysConfigItem{}

	dbParams := map[string]any{
		"pageSize": limit,
		"offset":   offset,
		"sort":     aParams.Sort,
	}

	where := " WHERE 1=1"
	if aParams.Sort != "" {
		where += " AND a.sort = :sort"
	}

	ctx, cancel := pnctx.DBContext()
	defer cancel()

	countSQL := "SELECT count(*) FROM db_sys_config a" + where
	total, err := utils.NamedCount(ctx, pnctx.DB, countSQL, dbParams)
	if err != nil {
		return
	}
	data.Total = total

	listSQL := "SELECT * FROM db_sys_config a" + where +
		" ORDER BY sort, config_id ASC LIMIT :pageSize OFFSET :offset"
	rows, err := pnctx.DB.NamedQueryContext(ctx, listSQL, dbParams)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var v models.SysConfig
		if err = rows.StructScan(&v); err != nil {
			return
		}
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
	if err = rows.Err(); err != nil {
		return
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
               VALUES (:sort, :key, :value, :remark, :patrn, :expansion)`
	_, err = pnctx.DB.NamedExecContext(ctx, sqlStr, map[string]any{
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
	sqlStr := "UPDATE db_sys_config SET value = :value WHERE config_id = :id"
	_, err = pnctx.DB.NamedExecContext(ctx, sqlStr, map[string]any{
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
	_, err = pnctx.DB.ExecContext(ctx,
		"DELETE FROM db_sys_config WHERE config_id = ANY($1) AND sort <> 'sys'",
		database.Array(ids),
	)
	if err == nil {
		c.refreshCache(pnctx)
	}
	return
}

// refreshCache 写操作完成后同步刷新全局系统参数缓存，确保 Page_getsysconfig 立即反映最新值。
func (c *SysConfigsService) refreshCache(pnctx *pncontext.PnContext) {
	if pnctx != nil && pnctx.DB != nil && core.GConfig != nil && core.GConfig.SysConfigCache != nil {
		_ = utils.LoadSysConfig(pnctx.DB, core.GConfig.SysConfigCache)
	}
}
