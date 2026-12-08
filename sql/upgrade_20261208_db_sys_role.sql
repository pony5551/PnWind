-- 清理用户角色 r_Users 里误配的系统管理权限键（角色管理、部门管理、基础设置等）：
-- 升级前的初始数据曾把 m_sysrole:menusetsave、m_sysconfigs:edit 等放进 r_Users，分配该角色的账号可以越权修改角色权限。
-- 只剔除这批系统管理权限键，业务方自己给 r_Users 勾上的其他权限原样保留。
-- 给还没有清理过 r_Users 的库执行一次；新建的库直接用 0001、0002，不用执行。和别的升级脚本没有先后关系。
--
-- 执行之前：不用停服务。执行完之后，带着 r_Users 在线着的账号按需清理令牌或重新登录生效。
SET client_encoding TO 'UTF8';

BEGIN;

DO $$
DECLARE
    bad_keys text[] := ARRAY[
        'm_sysadmin', 'm_sysrole', 'm_sysrole:list', 'm_sysrole:add', 'm_sysrole:edit',
        'm_sysrole:del', 'm_sysrole:menusetsave', 'm_sysrole:menusetget',
        'm_sysdept', 'm_sysdept:list', 'm_sysdept:add', 'm_sysdept:edit', 'm_sysdept:del',
        'm_sysconfigs:list', 'm_sysconfigs:edit', 'm_sysconfigs:loadsysconfig'
    ];
    cur text[];
BEGIN
    SELECT menuset INTO cur FROM db_sys_role WHERE code = 'r_Users' FOR UPDATE;
    IF NOT FOUND THEN
        RAISE EXCEPTION '角色表里没有 r_Users。升级中止，什么都没有改';
    END IF;
    IF NOT (cur && bad_keys) THEN
        RAISE EXCEPTION 'r_Users 已经不含这些系统管理权限键：这个库已经升级过。升级中止，什么都没有改';
    END IF;
    UPDATE db_sys_role
    SET menuset = COALESCE(
        ARRAY(SELECT k FROM unnest(cur) WITH ORDINALITY AS t(k, n) WHERE k <> ALL (bad_keys) ORDER BY n),
        '{}'
    )
    WHERE code = 'r_Users';
END $$;

COMMIT;
