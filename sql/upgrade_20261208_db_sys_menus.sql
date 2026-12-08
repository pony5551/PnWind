-- 为高危管理写操作按钮开启操作日志（loged = true）：覆盖角色、菜单、部门、基础设置、踢在线用户与日志删清。
-- 给还没有开启这批日志开关的库执行一次；新建的库直接用 0001、0002，不用执行。和别的升级脚本没有先后关系。
--
-- 执行之前：不用停服务，执行后下一次请求立即生效。
SET client_encoding TO 'UTF8';

BEGIN;

DO $$
DECLARE
    high_risk text[] := ARRAY[
        'm_sysrole:add', 'm_sysrole:edit', 'm_sysrole:del', 'm_sysrole:menusetsave', 'm_sysrole:switch',
        'm_sysmenus:add', 'm_sysmenus:edit', 'm_sysmenus:del',
        'm_sysdept:add', 'm_sysdept:edit', 'm_sysdept:del',
        'm_sysconfigs:add', 'm_sysconfigs:edit', 'm_sysconfigs:del', 'm_sysconfigs:loadsysconfig',
        'm_systokenlist:del', 'm_syslogopt:del', 'm_syslogopt:clear'
    ];
    total_found int;
    pending int;
BEGIN
    SELECT count(*) INTO total_found FROM db_sys_menus
    WHERE menu_type = 3 AND name = ANY(high_risk);
    IF total_found = 0 THEN
        RAISE EXCEPTION '找不到预期的系统管理按钮行：请确认当前库已初始化菜单表。升级中止，什么都没有改';
    END IF;
    SELECT count(*) INTO pending FROM db_sys_menus
    WHERE menu_type = 3 AND name = ANY(high_risk) AND loged = false;
    IF pending = 0 THEN
        RAISE EXCEPTION '高危管理按钮均已开启操作日志：这个库已经升级过。升级中止，什么都没有改';
    END IF;
    UPDATE db_sys_menus SET loged = true, updated_at = CURRENT_TIMESTAMP
    WHERE menu_type = 3 AND name = ANY(high_risk) AND loged = false;
END $$;

COMMIT;
