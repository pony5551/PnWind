package sysmgr

import (
	"strings"
	"testing"

	"github.com/pony5551/PnWind/core/validation"
	"github.com/pony5551/PnWind/syscore/utils"
	"github.com/pony5551/PnWind/sysmgr/models"
)

// TestValidateAvatar 验证头像安全白名单拦截 SVG、JavaScript、路径穿越与超长数据，放行合法位图与站内图片。
func TestValidateAvatar(t *testing.T) {
	valid := []string{
		"",
		"data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg==",
		"data:image/jpeg;base64,/9j/4AAQSkZJRgABAQAAAQABAAD/",
		"/static/avatar/default.png",
		"/assets/img/u_1.webp",
	}
	for _, v := range valid {
		if err := utils.ValidateAvatar(v); err != nil {
			t.Errorf("合法头像 %q 不应报错: %v", v, err)
		}
	}

	blocked := []string{
		"data:image/svg+xml;base64,PHN2ZyBvbmxvYWQ9YWxlcnQoMSk+PC9zdmc+",
		"data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==",
		"javascript:alert(1)",
		"https://evil.example.com/tracker.png",
		"/static/../../etc/passwd.png",
		"/uploads/evil.svg",
		"data:image/png;base64," + strings.Repeat("A", utils.MaxAvatarLength+10),
	}
	for _, bad := range blocked {
		if err := utils.ValidateAvatar(bad); err == nil {
			t.Errorf("危险头像 %q 应当被 ValidateAvatar 拒绝", bad)
		}
	}
}

// TestFixAuthsAndMenuFrameSrcValidation 验证按钮 auths 严格 JSON 字符串校验与 FrameSrc 阻断 javascript: 协议。
func TestFixAuthsAndMenuFrameSrcValidation(t *testing.T) {
	// 按钮类型（MenuType=3）合法 JSON 字符串
	f1 := models.MenusForm{MenuType: 3, Auths: []byte(`"m_sysdept:add"`)}
	if err := fixAuths(&f1); err != nil {
		t.Fatalf("合法按钮 auths 不应报错: %v", err)
	}
	if f1.Name != "m_sysdept:add" || string(f1.Auths) != `"m_sysdept:add"` {
		t.Fatalf("fixAuths 规范化结果异常: name=%q auths=%s", f1.Name, string(f1.Auths))
	}

	// 按钮传入 JSON 数组或对象必须拒绝
	for _, raw := range []string{`["m_sysdept:add"]`, `{"k":"v"}`, `""`, `null`} {
		f := models.MenusForm{MenuType: 3, Auths: []byte(raw)}
		if err := fixAuths(&f); err == nil {
			t.Errorf("非法按钮 auths=%s 应当被 fixAuths 拒绝", raw)
		}
	}

	// 菜单 FrameSrc 必须拒绝 javascript:/data: 等协议，允许空串与 http/https
	var badMenu models.MenusForm
	err := validation.Bind([]byte(`{"menuType":1,"title":"测试","name":"m_test","path":"/test","frameSrc":"javascript:alert(1)"}`), &badMenu)
	if err == nil {
		t.Fatal("MenusForm.FrameSrc 应当拒绝 javascript: 协议")
	}

	var goodMenu models.MenusForm
	err = validation.Bind([]byte(`{"menuType":1,"title":"测试","name":"m_test","path":"/test","frameSrc":"https://docs.example.com/guide"}`), &goodMenu)
	if err != nil {
		t.Fatalf("合法 https FrameSrc 不应校验失败: %v", err)
	}
}

// TestSysConfigsSecurityGuards 验证公开系统配置分组白名单与禁止新增 sys 分组配置。
func TestSysConfigsSecurityGuards(t *testing.T) {
	if !isPublicSysConfigKey("sys.siteName") || !isPublicSysConfigKey("web.pageSize") {
		t.Fatal("sys.* 与 web.* 应当在公开配置白名单内")
	}
	for _, priv := range []string{"smtp.password", "oss.secretKey", "internal.token", "secret.key"} {
		if isPublicSysConfigKey(priv) {
			t.Errorf("非公开配置键 %q 不应被 getsysconfig 返回", priv)
		}
	}

	// Insert 拒绝写入受保护的 sys 分组（在落库前即拦截）
	svc := &SysConfigsService{}
	err := svc.Insert(nil, &models.SysConfigAddForm{Sort: "sys", Key: "evil", Value: "1"})
	if err == nil || !strings.Contains(err.Error(), "不允许新增") {
		t.Fatalf("Insert 应当拒绝写入 sys 分组，实际 err=%v", err)
	}
}

// TestAdminStrongTypedFormBinding 验证管理员强类型表单拒绝漏传 status、越权状态值，并兼容基础设置页大分页软截断。
func TestAdminStrongTypedFormBinding(t *testing.T) {
	var sw models.SysAdminSwitchForm
	if err := validation.Bind([]byte(`{"id":1}`), &sw); err == nil {
		t.Fatal("SysAdminSwitchForm 漏传 status 时必须报错（防止默认 0 误停用）")
	}
	if err := validation.Bind([]byte(`{"id":1,"status":99}`), &sw); err == nil {
		t.Fatal("SysAdminSwitchForm 应当拒绝非法状态值 99")
	}
	if err := validation.Bind([]byte(`{"id":1,"status":0}`), &sw); err != nil || sw.Status == nil || *sw.Status != 0 {
		t.Fatalf("合法停用状态值 0 不应失败: err=%v status=%v", err, sw.Status)
	}
	if err := validation.Bind([]byte(`{"id":1,"status":1}`), &sw); err != nil || sw.Status == nil || *sw.Status != 1 {
		t.Fatalf("合法启用状态值 1 不应失败: err=%v status=%v", err, sw.Status)
	}

	var addForm models.SysAdminForm
	// gender 支持前端 -1（未设置）、0、1、2
	if err := validation.Bind([]byte(`{"username":"测试","gender":-1,"status":1}`), &addForm); err != nil {
		t.Fatalf("合法 SysAdminForm（gender=-1）不应失败: %v", err)
	}
	if err := validation.Bind([]byte(`{"username":"测试","gender":9,"status":1}`), &addForm); err == nil {
		t.Fatal("非法 gender=9 应当被拒绝")
	}

	// 基础设置页固定传 pageSize: 5000，Bind 须放行并由 Normalize 软截断至 MaxPageSize=1000
	var cfgParams models.SysConfigSearchParams
	if err := validation.Bind([]byte(`{"sort":"","pageSize":5000,"currentPage":1}`), &cfgParams); err != nil {
		t.Fatalf("SysConfigSearchParams 不应硬拒绝 pageSize=5000: %v", err)
	}
	limit, offset := cfgParams.Normalize(100)
	if limit != models.MaxPageSize || offset != 0 {
		t.Fatalf("Normalize 应将 5000 软截断为 %d，实际 limit=%d offset=%d", models.MaxPageSize, limit, offset)
	}
}
