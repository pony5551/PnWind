package utils

import (
	"context"
	"database/sql"
	"sync/atomic"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/syscore/hooks"

	"github.com/jmoiron/sqlx"
)

// onKickUsersHook 并发安全地存放会话吊销后的实时通知钩子（例如由 WebSocket 模块注册，用于即时踢断在线 WS 会话）。
var onKickUsersHook atomic.Pointer[func([]string)]

// SetKickUsersHook 注册会话吊销后的实时通知钩子（原子写入，并发安全）。
func SetKickUsersHook(fn func([]string)) {
	if fn == nil {
		onKickUsersHook.Store(nil)
		return
	}
	onKickUsersHook.Store(&fn)
}

// NotifyKickUsers 事务提交成功后调用，通知实时通信通道断开对应用户的在线会话，并向多播事件总线广播 SessionRevoked。
func NotifyKickUsers(userIDs []string) {
	if len(userIDs) == 0 {
		return
	}
	if fn := onKickUsersHook.Load(); fn != nil && *fn != nil {
		(*fn)(userIDs)
	}
	hooks.Default.EmitSessionRevoked(hooks.SessionRevokedEvent{UserIDs: userIDs})
}

type tokenExecQuerier interface {
	SelectContext(ctx context.Context, dest any, query string, args ...any) error
}

type tokenExecer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// DropAdminTrustedByIDs 在事务内清除指定管理员 id 集合在 db_sys_trusted 中的全部 30 天受信浏览器记录，
// 用于删除管理员、停用/禁用/冻结管理员或重置登录密码时收回免两步验证信任。
func DropAdminTrustedByIDs(ctx context.Context, q tokenExecer, ids ...int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := q.ExecContext(ctx, `DELETE FROM db_sys_trusted
		WHERE user_id IN (SELECT user_id FROM db_sys_admin WHERE id = ANY($1))`, database.Array(ids))
	return err
}

// DropAdminTokensByIDs 在事务内删除指定管理员 id 集合对应的所有在线令牌，并返回受影响的 user_id 列表。
func DropAdminTokensByIDs(ctx context.Context, q tokenExecQuerier, ids ...int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var uids []string
	err := q.SelectContext(ctx, &uids, `DELETE FROM db_sys_tokenlist
		WHERE user_type = 1
		  AND user_id IN (SELECT user_id FROM db_sys_admin WHERE id = ANY($1))
		RETURNING user_id`, database.Array(ids))
	return uids, err
}

// DropTokensByRoleCode 在事务内删除持有指定角色编码的所有在线令牌（排除不受角色 menuset 约束的 superadmin），并返回受影响的 user_id 列表。
// 当角色权限变更、角色停用或角色编码修改时调用，确保权限变更秒级生效。
func DropTokensByRoleCode(ctx context.Context, q tokenExecQuerier, roleCode string) ([]string, error) {
	if roleCode == "" {
		return nil, nil
	}
	var uids []string
	err := q.SelectContext(ctx, &uids, `DELETE FROM db_sys_tokenlist
		WHERE NOT (user_type = 1 AND user_id = 'superadmin')
		  AND $1 = ANY(roles)
		RETURNING user_id`, roleCode)
	return uids, err
}

// DropTokensByRoleIDs 在事务内删除持有指定角色 ID 集合中任一角色编码的所有在线令牌（排除 superadmin）。
// db_sys_role.code 为 varchar(50)，须显式转为 text 聚合为 text[]，才能与 db_sys_tokenlist.roles (text[]) 执行 && 重叠运算。
func DropTokensByRoleIDs(ctx context.Context, q tokenExecQuerier, roleIDs ...int64) ([]string, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	var uids []string
	err := q.SelectContext(ctx, &uids, `DELETE FROM db_sys_tokenlist
		WHERE NOT (user_type = 1 AND user_id = 'superadmin')
		  AND roles && (SELECT COALESCE(array_agg(code::text), '{}'::text[]) FROM db_sys_role WHERE id = ANY($1))
		RETURNING user_id`, database.Array(roleIDs))
	return uids, err
}

// DropUserTokensByIDs 在事务内删除指定用户 id 集合对应的所有在线令牌（user_type=2）。
func DropUserTokensByIDs(ctx context.Context, q tokenExecQuerier, ids ...int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var uids []string
	err := q.SelectContext(ctx, &uids, `DELETE FROM db_sys_tokenlist
		WHERE user_type = 2
		  AND user_id IN (SELECT user_id FROM db_sys_users WHERE id = ANY($1))
		RETURNING user_id`, database.Array(ids))
	return uids, err
}

// DropTokensByTokenRowIDs 删除指定令牌行 id 集合（强制下线），返回受影响的 user_id 列表。
func DropTokensByTokenRowIDs(ctx context.Context, q tokenExecQuerier, ids ...int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	var uids []string
	err := q.SelectContext(ctx, &uids, `DELETE FROM db_sys_tokenlist
		WHERE id = ANY($1)
		RETURNING user_id`, database.Array(ids))
	return uids, err
}

var (
	_ tokenExecQuerier = (*sqlx.DB)(nil)
	_ tokenExecQuerier = (*sqlx.Tx)(nil)
	_ tokenExecer      = (*sqlx.DB)(nil)
	_ tokenExecer      = (*sqlx.Tx)(nil)
)
