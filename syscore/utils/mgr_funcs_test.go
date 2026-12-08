package utils

import (
	"sync"
	"testing"

	"github.com/pony5551/PnWind/core"
)

func TestMgrFuncsEdgeSafety(t *testing.T) {
	if got := GMin(10, 3); got != 3 {
		t.Fatalf("GMin(10, 3) 期望 3，实际 %d", got)
	}
	if got := GMin("b", "a"); got != "a" {
		t.Fatalf("GMin(b, a) 期望 a，实际 %q", got)
	}
	if IsSlice(nil) {
		t.Fatal("IsSlice(nil) 应返回 false")
	}
	if !IsSlice([]int{1}) {
		t.Fatal("IsSlice([]int) 应返回 true")
	}
	if s := IArrToString(nil, ","); s != "" {
		t.Fatalf("IArrToString(nil) 应返回空串，实际 %q", s)
	}
	if s := IArrToString([]any{"a", 123, "b"}, ","); s != "a,b" {
		t.Fatalf("IArrToString 应安全跳过非字符串元素，实际 %q", s)
	}
	if s := IdsSliceToStrV2([]int64{}); s != "" {
		t.Fatalf("IdsSliceToStrV2 空切片应返回空串，实际 %q", s)
	}
	if s := IdsSliceToStrV2([]int64{1, 2}); s != "'1','2'" {
		t.Fatalf("IdsSliceToStrV2 结果不符: %q", s)
	}
	if CheckIsNumberArray(nil, "ids") || CheckIsStringArray(nil, "ids") || CheckIsMapArray(nil) {
		t.Fatal("nil 入参检查函数均应返回 false")
	}
	if CheckIsNumberArray(map[string]any{"ids": []any{nil}}, "ids") {
		t.Fatal("首元素为 nil 应返回 false")
	}
	// DbStructToMap 对 nil map / nil struct 均不应 panic
	DbStructToMap(nil, nil, "db")
	m := map[string]any{}
	DbStructToMap(m, nil, "db")

	// 并发调用 GoValidatorMap 不再修改全局 CustomTypeTagMap，在 -race 下零竞态
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				_, _ = GoValidatorMap(
					map[string]any{"n": float64(1.5), "arr": []int{1}},
					map[string]any{"n": "numeric64", "arr": "IsSlice"},
				)
			}
		}()
	}
	wg.Wait()
}

func TestGenerateSnowFlakeIdNilGuard(t *testing.T) {
	orig := core.GConfig.IdGen
	core.GConfig.IdGen = nil
	defer func() { core.GConfig.IdGen = orig }()

	if _, err := GenerateSnowFlakeId(); err == nil {
		t.Fatal("IdGen 未初始化时应当返回错误而非 panic")
	}
}

// TestRegisterRespCode 验证扩展响应码注册与并发读取：命中返回自定义文案，未命中回落 "UnKnow"，不影响内置码。
func TestRegisterRespCode(t *testing.T) {
	const testCode = -88001
	t.Cleanup(func() {
		extRespCodeMu.Lock()
		delete(extRespCodeMsgs, testCode)
		extRespCodeMu.Unlock()
	})

	if got := RespCodeEnum(testCode).CodeParse(); got != "UnKnow" {
		t.Fatalf("未注册扩展码期望返回 UnKnow，实际 %q", got)
	}
	RegisterRespCode(testCode, "业务自定义错误")
	if got := RespCodeEnum(testCode).CodeParse(); got != "业务自定义错误" {
		t.Fatalf("已注册扩展码期望返回自定义文案，实际 %q", got)
	}
	if got := RespCodeEnum(Resp_code_authFail30002).CodeParse(); got != "没有权限" {
		t.Fatalf("内置响应码不应受扩展表影响，实际 %q", got)
	}
}
