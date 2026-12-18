package core

import "fmt"

// RegisterExt 以类型安全的方式往应用容器的扩展表登记模块扩展对象。
// 若 app 为 nil，默认写入全局 GConfig，方便独立模块或单测使用。
func RegisterExt[T any](app *App, key string, ext T) {
	if app == nil {
		app = GConfig
	}
	if app == nil || app.SysExtension == nil || key == "" {
		return
	}
	app.SysExtension.Store(key, ext)
}

// GetExt 以类型安全的方式从应用容器扩展表读取指定键的扩展对象。
// 键不存在或类型不匹配时返回零值与 false，不发生 panic。
func GetExt[T any](app *App, key string) (T, bool) {
	var zero T
	if app == nil {
		app = GConfig
	}
	if app == nil || app.SysExtension == nil || key == "" {
		return zero, false
	}
	raw, ok := app.SysExtension.Load(key)
	if !ok || raw == nil {
		return zero, false
	}
	typed, ok := raw.(T)
	if !ok {
		return zero, false
	}
	return typed, true
}

// MustExt 读取指定键的类型安全扩展对象；不存在或类型不匹配时立即 panic，适用于启动期强依赖校验。
func MustExt[T any](app *App, key string) T {
	v, ok := GetExt[T](app, key)
	if !ok {
		panic(fmt.Sprintf("core.MustExt: 扩展 %q 未注册或类型不匹配", key))
	}
	return v
}

// RangeExt 遍历扩展表中所有满足目标类型 T（可为具体类型或接口类型）的扩展对象。
// 回调返回 false 时提前终止遍历。
func RangeExt[T any](app *App, fn func(key string, ext T) bool) {
	if app == nil {
		app = GConfig
	}
	if app == nil || app.SysExtension == nil || fn == nil {
		return
	}
	app.SysExtension.Range(func(key string, raw any) bool {
		if raw == nil {
			return true
		}
		if typed, ok := raw.(T); ok {
			return fn(key, typed)
		}
		return true
	})
}
