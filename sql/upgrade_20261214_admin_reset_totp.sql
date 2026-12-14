-- 升级脚本：为「管理员管理」（m_sysadmin）新增「重置两步验证」按钮（m_sysadmin:resettotp，开启操作日志），
-- 并为默认管理角色（r_AdminSuper、r_AdminSystem，仅限 parent_id = 1 管理端角色）幂等补齐该权限键。
-- 适用对象：已按升级前的 0001/0002 建表的存量数据库；新建的空库直接执行 0001_create_tables.sql 与 0002_seed_data.sql，无需执行本脚本。
--
-- 先后顺序：
--   须在已按 0001_create_tables.sql / 0002_seed_data.sql 建好管理员管理菜单（m_sysadmin）之后、启动新程序之前或维护窗口内执行。
--
-- 执行方式：
--   1. 无须停服务：整段放在单个事务里并设置 5 秒锁超时，前置检查不通过即中止回滚、什么都不改。
--   2. 按钮插入与角色权限追加均具备幂等性，重复执行安全无副作用。
--   3. 已登录在线的普通管理员账号（非 superadmin）需重新登录后在令牌 menuset 中生效。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查：确认菜单表、角色表及管理员管理页面菜单 m_sysadmin 已存在（按当前会话 search_path 查找）
DO $$
DECLARE
    sysadmin_menu_id bigint;
BEGIN
    IF to_regclass('db_sys_menus') IS NULL OR to_regclass('db_sys_role') IS NULL THEN
        RAISE EXCEPTION '未找到基础系统表（db_sys_menus / db_sys_role），请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;

    SELECT id INTO sysadmin_menu_id
    FROM db_sys_menus
    WHERE name = 'm_sysadmin' AND menu_class = 0 AND menu_type = 0;

    IF sysadmin_menu_id IS NULL THEN
        RAISE EXCEPTION '未找到管理员管理菜单 m_sysadmin，请先执行 0002_seed_data.sql。升级中止，什么都没有改';
    END IF;

    -- 同步菜单序列，避免已有自定义数据导致 nextval 与现有主键冲突
    PERFORM setval('db_sys_menus_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_menus), 1));

    -- 1. 幂等新增「重置两步验证」按钮行（每列均显式给非 NULL 值，loged = true 记录操作日志）
    INSERT INTO db_sys_menus (
        menu_class, menu_type, parent_id, title, name, path, component, rank,
        redirect, icon, extra_icon, enter_transition, leave_transition, active_path,
        auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag,
        show_link, show_parent, loged
    ) VALUES (
        0, 3, sysadmin_menu_id, '重置两步验证', 'm_sysadmin:resettotp', '', '', 11,
        '', '', '', '', '', '',
        '"m_sysadmin:resettotp"'::jsonb, '', true, false, false, false,
        true, false, true
    )
    ON CONFLICT (name) DO NOTHING;

    -- 2. 幂等为默认管理角色（仅限 parent_id = 1 管理端角色）追加 m_sysadmin:resettotp
    UPDATE db_sys_role
    SET menuset = menuset || ARRAY['m_sysadmin:resettotp']
    WHERE parent_id = 1
      AND code IN ('r_AdminSuper', 'r_AdminSystem')
      AND NOT ('m_sysadmin:resettotp' = ANY(menuset));
END $$;

COMMIT;
