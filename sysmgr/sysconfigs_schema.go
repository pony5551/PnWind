package sysmgr

import (
	"slices"
	"strings"

	"github.com/pony5551/PnWind/core/pncontext"
	"github.com/pony5551/PnWind/syscore/settings"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"

	"github.com/jmoiron/sqlx"
)

// SysConfigSchemaSaveForm 是按 Schema 分组批量保存系统配置的表单。
type SysConfigSchemaSaveForm struct {
	Group  string            `json:"group"  validate:"required,max=64" label:"配置分组" trim:"true"`
	Values map[string]string `json:"values" validate:"required"        label:"配置项集合"`
}

func hasAdminPerm(pnctx *pncontext.PnContext, permKey string) bool {
	if pnctx == nil || pnctx.TokenList == nil || pnctx.TokenList.GetUserType() != models.UserTypeAdmin {
		return false
	}
	if utils.IsSuperAdmin(pnctx) {
		return true
	}
	tok, ok := pnctx.TokenList.(*models.SysTokenList)
	if !ok || tok == nil {
		return false
	}
	return slices.Contains(tok.UserMenuSet, permKey)
}

// Page_schemaget 返回 Schema 分组配置元数据与当前数据库值（需具备 m_sysconfigs:list 权限）。
func (c *SysConfigsCont) Page_schemaget(pnctx *pncontext.PnContext) error {
	if !hasAdminPerm(pnctx, "m_sysconfigs:list") {
		return pnctx.RespErr(utils.Resp_code_authFail30002, "您没有【基础设置-列表】的操作权限")
	}
	rows, err := c.SVC.ReadAllMap(pnctx)
	if err != nil {
		return err
	}
	return pnctx.RespOK(settings.Default.Render(rows), "")
}

// Page_schemasave 按 Schema 分组批量校验并保存配置项，成功后刷新全局系统参数缓存（需具备 m_sysconfigs:edit 权限）。
func (c *SysConfigsCont) Page_schemasave(pnctx *pncontext.PnContext) error {
	if !hasAdminPerm(pnctx, "m_sysconfigs:edit") {
		return pnctx.RespErr(utils.Resp_code_authFail30002, "您没有【基础设置-修改】的操作权限")
	}
	var form SysConfigSchemaSaveForm
	if err := pnctx.Bind(&form); err != nil {
		return err
	}
	if err := c.SVC.SaveSchemaGroup(pnctx, &form); err != nil {
		return err
	}
	return pnctx.RespOK(nil, "配置已保存并立即生效")
}

// ReadAllMap 一次性读取 db_sys_config 当前全部键值映射（键为 "<sort>.<key>"）。
func (c *SysConfigsService) ReadAllMap(pnctx *pncontext.PnContext) (map[string]settings.RowMeta, error) {
	ctx, cancel := pnctx.DBContext()
	defer cancel()

	var list []models.SysConfig
	if err := pnctx.DB.SelectContext(ctx, &list, "SELECT config_id, sort, key, value, remark FROM db_sys_config ORDER BY sort, config_id ASC LIMIT 10000"); err != nil {
		return nil, err
	}
	out := make(map[string]settings.RowMeta, len(list))
	for _, r := range list {
		out[r.Sort+"."+r.Key] = settings.RowMeta{
			ConfigID: r.ConfigId,
			Value:    r.Value.String,
			Remark:   r.Remark.String,
		}
	}
	return out, nil
}

// SaveSchemaGroup 在单事务内校验并批量 UPSERT 指定 Schema 分组下的可写字段。
func (c *SysConfigsService) SaveSchemaGroup(pnctx *pncontext.PnContext, form *SysConfigSchemaSaveForm) error {
	group, ok := settings.Default.GetGroup(form.Group)
	if !ok {
		return pncontext.NewError(utils.Resp_code_paramParsel20002, "未找到对应的配置分组")
	}
	if group.Readonly || strings.EqualFold(group.Code, "sys") {
		return pncontext.NewError(utils.Resp_code_authFail30002, "该配置分组为系统只读分组，不允许修改")
	}

	fieldIndex := make(map[string]settings.FieldSpec, len(group.Fields))
	for _, f := range group.Fields {
		fieldIndex[f.Key] = f
	}

	type kvItem struct {
		Key    string
		Value  string
		Remark string
	}
	updates := make([]kvItem, 0, len(form.Values))
	for k, v := range form.Values {
		spec, exists := fieldIndex[k]
		if !exists {
			continue // 忽略不在 Schema 内的未知键，防止越权注入任意键
		}
		if spec.Readonly {
			continue
		}
		if err := settings.ValidateValue(spec, v); err != nil {
			return pncontext.NewError(utils.Resp_code_paramParsel20002, err.Error())
		}
		updates = append(updates, kvItem{
			Key:    spec.Key,
			Value:  v,
			Remark: spec.Label,
		})
	}
	if len(updates) == 0 {
		return nil
	}

	err := pnctx.Tx(func(tx *sqlx.Tx) error {
		ctx, cancel := pnctx.DBContext()
		defer cancel()
		for _, item := range updates {
			_, err := tx.ExecContext(ctx, `
INSERT INTO db_sys_config (sort, key, value, remark)
VALUES ($1, $2, $3, $4)
ON CONFLICT (sort, key) DO UPDATE SET value = EXCLUDED.value`,
				group.Code, item.Key, item.Value, item.Remark,
			)
			if err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.refreshCache(pnctx)
	return nil
}
