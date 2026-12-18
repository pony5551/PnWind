package utils

import (
	"context"
	"sync/atomic"

	"github.com/pony5551/PnWind/core/database"
	"github.com/pony5551/PnWind/syscore/session"
)

// onKickUsersHook 保留兼容的单槽位实时踢线钩子（新代码应直接订阅 hooks.Default.OnSessionRevoked）。
// Deprecated: 请改用 syscore/hooks.Default.OnSessionRevoked。
var onKickUsersHook atomic.Pointer[func([]string)]

// SetKickUsersHook 注册会话吊销后的实时通知钩子（保留兼容，推荐改用 hooks.Default.OnSessionRevoked）。
func SetKickUsersHook(fn func([]string)) {
	if fn == nil {
		onKickUsersHook.Store(nil)
		return
	}
	onKickUsersHook.Store(&fn)
}

// NotifyKickUsers 事务提交成功后调用：
//   - 同步清空本节点与外部缓存中的目标用户会话；
//   - 经集群同步总线向所有节点广播会话吊销（各节点收到后自动触发 hooks.Default.EmitSessionRevoked 踢断在线 WS）；
//   - 若外部仍有代码使用旧 SetKickUsersHook 则一并通知以保持兼容。
func NotifyKickUsers(userIDs []string) {
	if len(userIDs) == 0 {
		return
	}
	if fn := onKickUsersHook.Load(); fn != nil && *fn != nil {
		(*fn)(userIDs)
	}
	session.Default().InvalidateUsers(context.Background(), true, userIDs...)
}

// DropAdminTrustedByIDs 在事务内清除指定管理员 id 集合在 db_sys_trusted 中的全部 30 天受信浏览器记录，
// 用于删除管理员、停用/禁用/冻结管理员或重置登录密码时收回免两步验证信任。
func DropAdminTrustedByIDs(ctx context.Context, q database.Querier, ids ...int64) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `DELETE FROM db_sys_trusted
		WHERE user_id IN (SELECT user_id FROM db_sys_admin WHERE id = ANY($1))`, database.Array(ids))
	return err
}

// DropAdminTokensByIDs 在事务内删除指定管理员 id 集合对应的所有在线令牌，并返回受影响的 user_id 列表。
func DropAdminTokensByIDs(ctx context.Context, q database.Querier, ids ...int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return database.SelectScalar[string](ctx, q, `DELETE FROM db_sys_tokenlist
		WHERE user_type = 1
		  AND user_id IN (SELECT user_id FROM db_sys_admin WHERE id = ANY($1))
		RETURNING user_id`, database.Array(ids))
}

// DropTokensByRoleCode 在事务内删除持有指定角色编码的所有在线令牌（排除不受角色 menuset 约束的 superadmin），并返回受影响的 user_id 列表。
// 当角色权限变更、角色停用或角色编码修改时调用，确保权限变更秒级生效。
func DropTokensByRoleCode(ctx context.Context, q database.Querier, roleCode string) ([]string, error) {
	if roleCode == "" {
		return nil, nil
	}
	return database.SelectScalar[string](ctx, q, `DELETE FROM db_sys_tokenlist
		WHERE NOT (user_type = 1 AND user_id = 'superadmin')
		  AND $1 = ANY(roles)
		RETURNING user_id`, roleCode)
}

// DropTokensByRoleIDs 在事务内删除持有指定角色 ID 集合中任一角色编码的所有在线令牌（排除 superadmin）。
// db_sys_role.code 为 varchar(50)，须显式转为 text 聚合为 text[]，才能与 db_sys_tokenlist.roles (text[]) 执行 && 重叠运算。
func DropTokensByRoleIDs(ctx context.Context, q database.Querier, roleIDs ...int64) ([]string, error) {
	if len(roleIDs) == 0 {
		return nil, nil
	}
	return database.SelectScalar[string](ctx, q, `DELETE FROM db_sys_tokenlist
		WHERE NOT (user_type = 1 AND user_id = 'superadmin')
		  AND roles && (SELECT COALESCE(array_agg(code::text), '{}'::text[]) FROM db_sys_role WHERE id = ANY($1))
		RETURNING user_id`, database.Array(roleIDs))
}

// DropUserTokensByIDs 在事务内删除指定用户 id 集合对应的所有在线令牌（user_type=2）。
func DropUserTokensByIDs(ctx context.Context, q database.Querier, ids ...int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return database.SelectScalar[string](ctx, q, `DELETE FROM db_sys_tokenlist
		WHERE user_type = 2
		  AND user_id IN (SELECT user_id FROM db_sys_users WHERE id = ANY($1))
		RETURNING user_id`, database.Array(ids))
}

// DropTokensByTokenRowIDs 删除指定令牌行 id 集合（强制下线），返回受影响的 user_id 列表。
func DropTokensByTokenRowIDs(ctx context.Context, q database.Querier, ids ...int64) ([]string, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	return database.SelectScalar[string](ctx, q, `DELETE FROM db_sys_tokenlist
		WHERE id = ANY($1)
		RETURNING user_id`, database.Array(ids))
}
