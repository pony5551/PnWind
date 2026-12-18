package core

import (
	"os"
	"path/filepath"
	"testing"

	log "github.com/pony5551/PnWind/core/pnlogrus"
)

type testExtSample struct {
	Tag string
}

type testExtIface interface {
	Kind() string
}

func (s *testExtSample) Kind() string { return s.Tag }

type stubModule struct {
	name string
}

func (m stubModule) Name() string { return m.name }

func TestRegisterAndGetExt(t *testing.T) {
	app := NewApp()
	if _, ok := GetExt[*testExtSample](app, "sample"); ok {
		t.Fatal("未注册扩展不应命中")
	}

	RegisterExt(app, "sample", &testExtSample{Tag: "v2"})
	got, ok := GetExt[*testExtSample](app, "sample")
	if !ok || got.Tag != "v2" {
		t.Fatalf("GetExt 期望 Tag=v2，实际 ok=%v, got=%+v", ok, got)
	}
	if _, ok := GetExt[string](app, "sample"); ok {
		t.Fatal("类型不匹配时应返回 false")
	}

	var matched []string
	RangeExt[testExtIface](app, func(key string, ext testExtIface) bool {
		matched = append(matched, key+":"+ext.Kind())
		return true
	})
	if len(matched) != 1 || matched[0] != "sample:v2" {
		t.Fatalf("RangeExt 期望 [sample:v2]，实际 %v", matched)
	}
}

func TestAppUseDuplicatePanics(t *testing.T) {
	app := NewApp()
	app.Use(stubModule{name: "alpha"})

	defer func() {
		if r := recover(); r == nil {
			t.Fatal("重复注册同名模块应 panic")
		}
	}()
	app.Use(stubModule{name: "alpha"})
}

func TestRouterConfigsAndEnvOverride(t *testing.T) {
	dir := t.TempDir()
	// Windows 下删除临时目录前必须先释放日志句柄（t.Cleanup LIFO，早于 TempDir 清理执行）
	t.Cleanup(func() { log.Close() })
	cfgPath := filepath.Join(dir, "cfg.json")
	content := `{
		"DeviceId": 7,
		"ServerAddr": ":9001",
		"LoadRouters": [{"name": "web", "prefix": "/web"}],
		"LoadRuters": [{"name": "legacy", "prefix": "/legacy"}]
	}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}

	app := NewApp()
	if err := app.LoadConfig(cfgPath); err != nil {
		t.Fatalf("LoadConfig 失败: %v", err)
	}

	items, err := app.RouterConfigs()
	if err != nil {
		t.Fatalf("RouterConfigs 失败: %v", err)
	}
	if len(items) != 1 || items[0].Name != "web" {
		t.Fatalf("应优先读取 LoadRouters，实际 %+v", items)
	}

	t.Setenv("PNWIND_SERVER_ADDR", ":19001")
	t.Setenv("PNWIND_DEVICE_ID", "42")
	t.Setenv("PNWIND_LOG_DIR", filepath.Join(dir, "logs"))
	if err := app.ApplyConfig(); err != nil {
		t.Fatalf("ApplyConfig 失败: %v", err)
	}
	if app.ServerAddr != ":19001" {
		t.Fatalf("环境变量应覆盖 ServerAddr，期望 :19001，实际 %q", app.ServerAddr)
	}
	if app.DeviceId != 42 {
		t.Fatalf("环境变量应覆盖 DeviceId，期望 42，实际 %d", app.DeviceId)
	}
}

func TestRouterConfigsFallbackLegacyKey(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "legacy.json")
	content := `{"LoadRuters": [{"name": "web", "prefix": "/web"}]}`
	if err := os.WriteFile(cfgPath, []byte(content), 0o600); err != nil {
		t.Fatalf("写入临时配置失败: %v", err)
	}

	app := NewApp()
	if err := app.LoadConfig(cfgPath); err != nil {
		t.Fatalf("LoadConfig 失败: %v", err)
	}
	items, err := app.RouterConfigs()
	if err != nil {
		t.Fatalf("RouterConfigs 失败: %v", err)
	}
	if len(items) != 1 || items[0].Name != "web" || items[0].Prefix != "/web" {
		t.Fatalf("回退读取 LoadRuters 失败: %+v", items)
	}
}
