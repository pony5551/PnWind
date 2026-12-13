-- 升级脚本：为管理员个人中心（m_profile）新增「修改密码」按钮（m_profile:password，开启操作日志），
-- 并为默认管理角色及已有个人中心权限的角色补齐该权限键。
-- 适用对象：已按升级前的 0001/0002 建表的存量数据库；新建的空库直接执行 0001_create_tables.sql 与 0002_seed_data.sql，无需执行本脚本。
--
-- 先后顺序：
--   须在已执行 upgrade_20261208_dual_user_auth.sql（已存在 m_profile 菜单）之后、启动新程序之前或维护窗口内执行。
--
-- 执行方式：
--   1. 无须停服务：整段放在单个事务里并设置 5 秒锁超时，前置检查不通过即中止回滚、什么都不改。
--   2. 按钮插入与角色权限追加均具备幂等性，重复执行安全无副作用。
--   3. 已登录在线的普通管理员账号（非 superadmin）需重新登录后在令牌 menuset 中生效。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查：确认菜单表、角色表及管理员个人中心页面菜单 m_profile 已存在（按当前会话 search_path 查找）
DO $$
DECLARE
    admin_profile_id bigint;
BEGIN
    IF to_regclass('db_sys_menus') IS NULL OR to_regclass('db_sys_role') IS NULL THEN
        RAISE EXCEPTION '未找到基础系统表（db_sys_menus / db_sys_role），请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;

    SELECT id INTO admin_profile_id
    FROM db_sys_menus
    WHERE name = 'm_profile' AND menu_class = 0 AND menu_type = 0;

    IF admin_profile_id IS NULL THEN
        RAISE EXCEPTION '未找到管理员个人中心菜单 m_profile，请先执行 upgrade_20261208_dual_user_auth.sql。升级中止，什么都没有改';
    END IF;

    -- 同步菜单序列，避免已有自定义数据导致 nextval 与现有主键冲突
    PERFORM setval('db_sys_menus_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_menus), 1));

    -- 1. 幂等新增「修改密码」按钮行（每列均显式给非 NULL 值，loged = true 记录脱敏操作日志）
    INSERT INTO db_sys_menus (
        menu_class, menu_type, parent_id, title, name, path, component, rank,
        redirect, icon, extra_icon, enter_transition, leave_transition, active_path,
        auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag,
        show_link, show_parent, loged
    ) VALUES (
        0, 3, admin_profile_id, '修改密码', 'm_profile:password', '', '', 7,
        '', '', '', '', '', '',
        '"m_profile:password"'::jsonb, '', true, false, false, false,
        true, false, true
    )
    ON CONFLICT (name) DO NOTHING;

    -- 2. 幂等为默认管理角色及已有管理员个人中心权限的角色追加 m_profile:password
    UPDATE db_sys_role
    SET menuset = menuset || ARRAY['m_profile:password']
    WHERE (
          code IN ('r_AdminSuper', 'r_AdminSystem')
          OR 'm_profile' = ANY(menuset)
          OR 'm_profile:get' = ANY(menuset)
    )
      AND NOT ('m_profile:password' = ANY(menuset));
END $$;

COMMIT;
