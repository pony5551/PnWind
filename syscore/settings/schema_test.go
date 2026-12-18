package settings

import "testing"

func TestRegistryOrderRenderAndValidation(t *testing.T) {
	reg := NewRegistry()
	reg.RegisterGroup(GroupSpec{
		Code:  "biz",
		Title: "业务设置",
		Order: 30,
		Fields: []FieldSpec{
			{Key: "retries", Label: "重试次数", Type: FieldInt, Default: "3", Required: true},
			{Key: "mode", Label: "模式", Type: FieldSelect, Default: "fast", Options: []Option{{Label: "快", Value: "fast"}, {Label: "稳", Value: "safe"}}},
			{Key: "extra", Label: "扩展JSON", Type: FieldJSON},
		},
	})
	reg.RegisterGroup(GroupSpec{
		Code:     "sys",
		Title:    "系统信息",
		Order:    10,
		Readonly: true,
		Fields:   []FieldSpec{{Key: "name", Label: "名称", Type: FieldString, Default: "PnWind"}},
	})

	views := reg.Render(map[string]RowMeta{
		"biz.retries": {ConfigID: 101, Value: "5"},
	})
	if len(views) != 2 || views[0].Code != "sys" || views[1].Code != "biz" {
		t.Fatalf("分组排序不对: %+v", views)
	}
	if !views[0].Fields[0].Readonly {
		t.Fatal("只读分组下的字段应自动继承 Readonly=true")
	}
	if views[1].Fields[0].Value != "5" || views[1].Fields[0].ConfigID != 101 || !views[1].Fields[0].Exists {
		t.Fatalf("数据库当前值未合并: %+v", views[1].Fields[0])
	}
	if views[1].Fields[1].Value != "fast" || views[1].Fields[1].Exists {
		t.Fatalf("缺失行应回落到默认值: %+v", views[1].Fields[1])
	}

	if err := ValidateValue(views[1].Fields[0].FieldSpec, "abc"); err == nil {
		t.Fatal("非法整数应校验失败")
	}
	if err := ValidateValue(views[1].Fields[1].FieldSpec, "unknown"); err == nil {
		t.Fatal("非允许选项应校验失败")
	}
	if err := ValidateValue(views[1].Fields[2].FieldSpec, "{bad"); err == nil {
		t.Fatal("非法 JSON 应校验失败")
	}
	if err := ValidateValue(views[1].Fields[2].FieldSpec, `{"ok":true}`); err != nil {
		t.Fatalf("合法 JSON 不应报错: %v", err)
	}
}
