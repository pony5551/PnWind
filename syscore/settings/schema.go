// Package settings 提供 Schema 化分组系统配置注册中心。
//
// 底座预置 sys（系统信息只读）与 web（站点与展示设置）两个分组；
// 外部业务模块可在 Module.Init() 中调用 settings.Default.RegisterGroup(...) 注册专属配置分组，
// 管理端「基础设置」页将自动渲染对应的分组标签页与控件，无需改动底座前后端代码。
package settings

import (
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// FieldType 定义配置项在前端表单中渲染的控件与校验类型。
type FieldType string

const (
	FieldString   FieldType = "string"
	FieldInt      FieldType = "int"
	FieldBool     FieldType = "bool"
	FieldSelect   FieldType = "select"
	FieldTextarea FieldType = "textarea"
	FieldJSON     FieldType = "json"
)

// Option 表示 FieldSelect 类型配置的可选项。
type Option struct {
	Label string `json:"label"`
	Value string `json:"value"`
}

// FieldSpec 描述分组内单个配置项的元信息。
type FieldSpec struct {
	Key         string    `json:"key"`
	Label       string    `json:"label"`
	Description string    `json:"description,omitempty"`
	Type        FieldType `json:"type"`
	Default     string    `json:"default,omitempty"`
	Placeholder string    `json:"placeholder,omitempty"`
	Options     []Option  `json:"options,omitempty"`
	Readonly    bool      `json:"readonly,omitempty"`
	Required    bool      `json:"required,omitempty"`
}

// GroupSpec 描述一个配置分组（对应 db_sys_config.sort）。
type GroupSpec struct {
	Code        string      `json:"code"`
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	Icon        string      `json:"icon,omitempty"`
	Order       int         `json:"order"`
	Readonly    bool        `json:"readonly,omitempty"`
	Fields      []FieldSpec `json:"fields"`
}

// RowMeta 表示数据库中已落盘的一行配置信息。
type RowMeta struct {
	ConfigID int64
	Value    string
	Remark   string
}

// FieldView 是合并了数据库当前值后的配置项视图，供前端直接渲染。
type FieldView struct {
	FieldSpec
	Value    string `json:"value"`
	ConfigID int64  `json:"config_id"`
	Exists   bool   `json:"exists"`
}

// GroupView 是合并了数据库当前值后的分组视图。
type GroupView struct {
	Code        string      `json:"code"`
	Title       string      `json:"title"`
	Description string      `json:"description,omitempty"`
	Icon        string      `json:"icon,omitempty"`
	Order       int         `json:"order"`
	Readonly    bool        `json:"readonly,omitempty"`
	Fields      []FieldView `json:"fields"`
}

// Registry 是并发安全的配置 Schema 注册中心。
type Registry struct {
	mu     sync.RWMutex
	groups map[string]GroupSpec
}

// Default 是平台默认配置注册中心。
var Default = NewRegistry()

// NewRegistry 创建新的配置注册中心实例。
func NewRegistry() *Registry {
	return &Registry{
		groups: make(map[string]GroupSpec),
	}
}

// RegisterGroup 注册或覆盖一个配置分组（按 group.Code 去重）。
func (r *Registry) RegisterGroup(group GroupSpec) {
	code := strings.TrimSpace(group.Code)
	if code == "" {
		return
	}
	group.Code = code
	fields := make([]FieldSpec, len(group.Fields))
	for i, f := range group.Fields {
		if f.Type == "" {
			f.Type = FieldString
		}
		if len(f.Options) > 0 {
			f.Options = append([]Option(nil), f.Options...)
		}
		fields[i] = f
	}
	group.Fields = fields

	r.mu.Lock()
	r.groups[code] = group
	r.mu.Unlock()
}

// GetGroup 查询指定分组的定义。
func (r *Registry) GetGroup(code string) (GroupSpec, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	g, ok := r.groups[strings.TrimSpace(code)]
	if !ok {
		return GroupSpec{}, false
	}
	g.Fields = append([]FieldSpec(nil), g.Fields...)
	return g, true
}

// Groups 返回按 Order 升序、Code 字典序排列的全部已注册分组定义。
func (r *Registry) Groups() []GroupSpec {
	r.mu.RLock()
	out := make([]GroupSpec, 0, len(r.groups))
	for _, g := range r.groups {
		copied := g
		copied.Fields = append([]FieldSpec(nil), g.Fields...)
		out = append(out, copied)
	}
	r.mu.RUnlock()

	slices.SortFunc(out, func(a, b GroupSpec) int {
		if a.Order != b.Order {
			if a.Order < b.Order {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Code, b.Code)
	})
	return out
}

// Render 将注册中心中的所有分组与数据库当前值（键格式 "<sort>.<key>"）合并为前端可直接渲染的视图列表。
func (r *Registry) Render(rows map[string]RowMeta) []GroupView {
	groups := r.Groups()
	out := make([]GroupView, 0, len(groups))
	for _, g := range groups {
		gv := GroupView{
			Code:        g.Code,
			Title:       g.Title,
			Description: g.Description,
			Icon:        g.Icon,
			Order:       g.Order,
			Readonly:    g.Readonly,
			Fields:      make([]FieldView, 0, len(g.Fields)),
		}
		for _, f := range g.Fields {
			fullKey := g.Code + "." + f.Key
			fv := FieldView{
				FieldSpec: f,
				Value:     f.Default,
			}
			if g.Readonly {
				fv.Readonly = true
			}
			if meta, ok := rows[fullKey]; ok {
				fv.Exists = true
				fv.ConfigID = meta.ConfigID
				if meta.Value != "" {
					fv.Value = meta.Value
				} else {
					fv.Value = ""
				}
			}
			gv.Fields = append(gv.Fields, fv)
		}
		out = append(out, gv)
	}
	return out
}

// ValidateValue 按 FieldSpec 定义校验即将保存的配置值。
func ValidateValue(spec FieldSpec, val string) error {
	trimmed := strings.TrimSpace(val)
	if spec.Required && trimmed == "" {
		return fmt.Errorf("配置项【%s】不能为空", spec.Label)
	}
	if trimmed == "" {
		return nil
	}
	switch spec.Type {
	case FieldInt:
		if _, err := strconv.ParseInt(trimmed, 10, 64); err != nil {
			return fmt.Errorf("配置项【%s】必须为整数", spec.Label)
		}
	case FieldBool:
		switch strings.ToLower(trimmed) {
		case "0", "1", "true", "false":
		default:
			return fmt.Errorf("配置项【%s】必须为布尔开关值（1/0 或 true/false）", spec.Label)
		}
	case FieldSelect:
		if len(spec.Options) > 0 {
			matched := false
			for _, o := range spec.Options {
				if o.Value == trimmed {
					matched = true
					break
				}
			}
			if !matched {
				return fmt.Errorf("配置项【%s】的取值不在允许选项内", spec.Label)
			}
		}
	case FieldJSON:
		if !json.Valid([]byte(trimmed)) {
			return fmt.Errorf("配置项【%s】不是合法的 JSON 格式", spec.Label)
		}
	}
	return nil
}

func init() {
	Default.RegisterGroup(GroupSpec{
		Code:        "web",
		Title:       "站点与展示",
		Description: "站点名称、分页默认行为与联系备案信息，保存后立即刷新系统参数缓存",
		Icon:        "ri:global-line",
		Order:       10,
		Fields: []FieldSpec{
			{Key: "name", Label: "站点名称", Description: "显示在登录页及管理后台标题栏", Type: FieldString, Default: "PnWind 管理后台", Required: true},
			{Key: "status", Label: "站点状态", Description: "控制站点运行状态标记", Type: FieldSelect, Default: "1", Options: []Option{{Label: "正常运行", Value: "1"}, {Label: "维护中", Value: "0"}}},
			{Key: "pageSize", Label: "默认每页条数", Description: "所有表格列表页面的默认分页大小", Type: FieldInt, Default: "50", Required: true},
			{Key: "pageSizeOptions", Label: "分页条数选项", Description: "逗号分隔的分页器可选值列表", Type: FieldString, Default: "20,50,100,200,500,1000", Required: true},
			{Key: "onlineflag", Label: "在线客服开关", Description: "是否启用站点在线客服入口", Type: FieldBool, Default: "1"},
			{Key: "companyname", Label: "公司名称", Type: FieldString, Placeholder: "请输入主体或企业名称"},
			{Key: "companyAddress", Label: "公司地址", Type: FieldString, Placeholder: "请输入办公地址"},
			{Key: "url", Label: "站点地址", Type: FieldString, Placeholder: "https://example.com"},
			{Key: "master.mobile", Label: "联系手机", Type: FieldString},
			{Key: "master.tel", Label: "联系电话", Type: FieldString},
			{Key: "master.email", Label: "联系邮箱", Type: FieldString},
			{Key: "beian", Label: "备案信息", Type: FieldString, Placeholder: "例如：沪ICP备XXXXXXXX号"},
			{Key: "ramark", Label: "站点说明", Type: FieldTextarea, Placeholder: "展示或备忘说明"},
		},
	})

	Default.RegisterGroup(GroupSpec{
		Code:        "sys",
		Title:       "系统标识",
		Description: "系统级只读元信息（受保护分组，仅作展示参考）",
		Icon:        "ri:shield-check-line",
		Order:       20,
		Readonly:    true,
		Fields: []FieldSpec{
			{Key: "name", Label: "系统名称", Type: FieldString, Default: "PnWind", Readonly: true},
			{Key: "version", Label: "系统版本", Type: FieldString, Default: "2.0.0", Readonly: true},
			{Key: "url", Label: "系统官网", Type: FieldString, Readonly: true},
			{Key: "copyright", Label: "版权信息", Type: FieldString, Readonly: true},
			{Key: "contact", Label: "联系方式", Type: FieldString, Readonly: true},
		},
	})
}
