// Package hooks 提供平台级强类型多播生命周期事件总线，供内核业务层与外部业务模块解耦联动。
// 取代单槽位回调函数限制：多个模块可同时订阅同一事件，互不覆盖。
package hooks

import (
	"context"
	"sync"
	"sync/atomic"

	log "github.com/pony5551/PnWind/core/pnlogrus"
)

// AuthEvent 登录认证生命周期事件（管理员与普通用户共用）。
type AuthEvent struct {
	UserType int16  // 1=管理员，2=普通用户
	UserID   string // 账号标识（管理员为 user_id，用户为登录账号或 user_id）
	IP       string // 请求来源 IP
	Source   string // 认证来源：local / ldap / oidc
}

// SessionRevokedEvent 会话被强制下线或吊销事件（改密、禁用、改权限、踢下线等）。
type SessionRevokedEvent struct {
	UserIDs []string
	Reason  string
}

// UserEvent 普通用户生命周期变更事件（created / updated / disabled / deleted）。
type UserEvent struct {
	UserIDs []string
	Action  string
}

// RoleEvent 角色生命周期变更事件（updated / menuset / deleted）。
type RoleEvent struct {
	RoleIDs  []int64
	RoleCode string
	Action   string
}

// ConfigReloadEvent 系统参数重新加载完成事件。
type ConfigReloadEvent struct {
	Count int
}

type subEntry[F any] struct {
	id uint64
	fn F
}

// Bus 是并发安全的多播事件总线。
// 所有触发操作在读锁下拷贝监听器快照后再执行，避免回调内再次注册/取消订阅导致死锁。
type Bus struct {
	mu               sync.RWMutex
	nextID           atomic.Uint64
	beforeAdminLogin []subEntry[func(context.Context, AuthEvent) error]
	afterAdminLogin  []subEntry[func(context.Context, AuthEvent)]
	beforeUserLogin  []subEntry[func(context.Context, AuthEvent) error]
	afterUserLogin   []subEntry[func(context.Context, AuthEvent)]
	sessionRevoked   []subEntry[func(SessionRevokedEvent)]
	userChanged      []subEntry[func(UserEvent)]
	roleChanged      []subEntry[func(RoleEvent)]
	configReloaded   []subEntry[func(ConfigReloadEvent)]
}

// Default 是全局默认事件总线；单元测试可使用 NewBus() 构造隔离实例。
var Default = NewBus()

// NewBus 创建一个新的独立事件总线实例。
func NewBus() *Bus {
	return &Bus{}
}

func appendSub[F any](mu *sync.RWMutex, seq *atomic.Uint64, list *[]subEntry[F], fn F) func() {
	id := seq.Add(1)
	mu.Lock()
	*list = append(*list, subEntry[F]{id: id, fn: fn})
	mu.Unlock()
	return func() {
		mu.Lock()
		defer mu.Unlock()
		cur := *list
		for i := range cur {
			if cur[i].id == id {
				*list = append(cur[:i], cur[i+1:]...)
				return
			}
		}
	}
}

func snapshotSubs[F any](mu *sync.RWMutex, list []subEntry[F]) []F {
	mu.RLock()
	defer mu.RUnlock()
	if len(list) == 0 {
		return nil
	}
	out := make([]F, len(list))
	for i := range list {
		out[i] = list[i].fn
	}
	return out
}

func safeCall(eventName string, fn func()) {
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("hooks.%s 回调发生 panic: %v", eventName, r)
		}
	}()
	fn()
}

// OnBeforeAdminLogin 注册管理员登录前拦截钩子；返回非 nil 错误时中止登录（支持返回 *pncontext.Error）。
func (b *Bus) OnBeforeAdminLogin(fn func(context.Context, AuthEvent) error) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.beforeAdminLogin, fn)
}

// EmitBeforeAdminLogin 按注册顺序触发管理员登录前钩子，首个错误即短路返回。
func (b *Bus) EmitBeforeAdminLogin(ctx context.Context, ev AuthEvent) error {
	for _, fn := range snapshotSubs(&b.mu, b.beforeAdminLogin) {
		if err := fn(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

// OnAfterAdminLogin 注册管理员登录成功后的通知钩子。
func (b *Bus) OnAfterAdminLogin(fn func(context.Context, AuthEvent)) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.afterAdminLogin, fn)
}

// EmitAfterAdminLogin 触发管理员登录成功通知钩子（单监听器 panic 隔离，不影响主流程与其他监听器）。
func (b *Bus) EmitAfterAdminLogin(ctx context.Context, ev AuthEvent) {
	for _, fn := range snapshotSubs(&b.mu, b.afterAdminLogin) {
		safeCall("AfterAdminLogin", func() { fn(ctx, ev) })
	}
}

// OnBeforeUserLogin 注册普通用户登录前拦截钩子；返回非 nil 错误时中止登录。
func (b *Bus) OnBeforeUserLogin(fn func(context.Context, AuthEvent) error) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.beforeUserLogin, fn)
}

// EmitBeforeUserLogin 按注册顺序触发普通用户登录前钩子，首个错误即短路返回。
func (b *Bus) EmitBeforeUserLogin(ctx context.Context, ev AuthEvent) error {
	for _, fn := range snapshotSubs(&b.mu, b.beforeUserLogin) {
		if err := fn(ctx, ev); err != nil {
			return err
		}
	}
	return nil
}

// OnAfterUserLogin 注册普通用户登录成功后的通知钩子。
func (b *Bus) OnAfterUserLogin(fn func(context.Context, AuthEvent)) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.afterUserLogin, fn)
}

// EmitAfterUserLogin 触发普通用户登录成功通知钩子。
func (b *Bus) EmitAfterUserLogin(ctx context.Context, ev AuthEvent) {
	for _, fn := range snapshotSubs(&b.mu, b.afterUserLogin) {
		safeCall("AfterUserLogin", func() { fn(ctx, ev) })
	}
}

// OnSessionRevoked 注册会话吊销/踢下线多播通知钩子。
func (b *Bus) OnSessionRevoked(fn func(SessionRevokedEvent)) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.sessionRevoked, fn)
}

// EmitSessionRevoked 广播会话吊销事件（切片拷贝隔离，防止监听器篡改）。
func (b *Bus) EmitSessionRevoked(ev SessionRevokedEvent) {
	if len(ev.UserIDs) == 0 {
		return
	}
	for _, fn := range snapshotSubs(&b.mu, b.sessionRevoked) {
		cloned := SessionRevokedEvent{
			UserIDs: append([]string(nil), ev.UserIDs...),
			Reason:  ev.Reason,
		}
		safeCall("SessionRevoked", func() { fn(cloned) })
	}
}

// OnUserChanged 注册用户变更通知钩子。
func (b *Bus) OnUserChanged(fn func(UserEvent)) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.userChanged, fn)
}

// EmitUserChanged 广播用户变更事件。
func (b *Bus) EmitUserChanged(ev UserEvent) {
	if len(ev.UserIDs) == 0 {
		return
	}
	for _, fn := range snapshotSubs(&b.mu, b.userChanged) {
		cloned := UserEvent{
			UserIDs: append([]string(nil), ev.UserIDs...),
			Action:  ev.Action,
		}
		safeCall("UserChanged", func() { fn(cloned) })
	}
}

// OnRoleChanged 注册角色变更通知钩子。
func (b *Bus) OnRoleChanged(fn func(RoleEvent)) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.roleChanged, fn)
}

// EmitRoleChanged 广播角色变更事件。
func (b *Bus) EmitRoleChanged(ev RoleEvent) {
	for _, fn := range snapshotSubs(&b.mu, b.roleChanged) {
		cloned := RoleEvent{
			RoleIDs:  append([]int64(nil), ev.RoleIDs...),
			RoleCode: ev.RoleCode,
			Action:   ev.Action,
		}
		safeCall("RoleChanged", func() { fn(cloned) })
	}
}

// OnConfigReloaded 注册系统参数刷新通知钩子。
func (b *Bus) OnConfigReloaded(fn func(ConfigReloadEvent)) func() {
	if fn == nil {
		return func() {}
	}
	return appendSub(&b.mu, &b.nextID, &b.configReloaded, fn)
}

// EmitConfigReloaded 广播系统参数刷新事件。
func (b *Bus) EmitConfigReloaded(ev ConfigReloadEvent) {
	for _, fn := range snapshotSubs(&b.mu, b.configReloaded) {
		safeCall("ConfigReloaded", func() { fn(ev) })
	}
}
