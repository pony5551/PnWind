-- 升级脚本：完善管理员与普通用户独立「账户设置」所需的库表列与菜单按钮权限：
--   1. 用户表 db_sys_users 新增 avatar 列（text NOT NULL DEFAULT ''），支持普通用户自主维护头像；
--   2. 管理员个人中心（m_profile）新增按钮：m_profile:edit、m_profile:setavatar、m_profile:logs；
--   3. 普通用户个人中心（m_myprofile）新增按钮：m_myprofile:edit、m_myprofile:setavatar、m_myprofile:logs、m_myprofile:paypassword；
--   4. 幂等为对应角色补齐上述权限键（管理端角色仅补 m_profile:*，用户端角色仅补 m_myprofile:*，双通道严格隔离）。
--
-- 适用对象：已按升级前的 0001/0002 建表的存量数据库；新建的空库直接执行 0001_create_tables.sql 与 0002_seed_data.sql，无需执行本脚本。
-- 先后顺序：须在已执行 upgrade_20261208_dual_user_auth.sql 与 upgrade_20261213_db_sys_admin_remark.sql 之后执行。
-- 执行方式：无须停服务；整段放在单个事务里并设置 5 秒锁超时，前置检查不通过即中止回滚、什么都不改，重复执行具备幂等性。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    admin_profile_id bigint;
    user_profile_id  bigint;
BEGIN
    IF to_regclass('db_sys_users') IS NULL
       OR to_regclass('db_sys_menus') IS NULL
       OR to_regclass('db_sys_role') IS NULL THEN
        RAISE EXCEPTION '未找到基础系统表（db_sys_users / db_sys_menus / db_sys_role），请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;

    SELECT id INTO admin_profile_id
    FROM db_sys_menus
    WHERE name = 'm_profile' AND menu_class = 0 AND menu_type = 0;
    IF admin_profile_id IS NULL THEN
        RAISE EXCEPTION '未找到管理员个人中心菜单 m_profile，请先执行 upgrade_20261208_dual_user_auth.sql。升级中止，什么都没有改';
    END IF;

    SELECT id INTO user_profile_id
    FROM db_sys_menus
    WHERE name = 'm_myprofile' AND menu_class = 1 AND menu_type = 0;
    IF user_profile_id IS NULL THEN
        RAISE EXCEPTION '未找到用户个人中心菜单 m_myprofile，请先执行 upgrade_20261208_dual_user_auth.sql。升级中止，什么都没有改';
    END IF;

    -- 1. db_sys_users 补齐头像列（即时元数据变更）
    ALTER TABLE db_sys_users ADD COLUMN IF NOT EXISTS avatar text NOT NULL DEFAULT '';
    COMMENT ON COLUMN db_sys_users.avatar IS '头像';

    -- 2. 同步菜单序列并幂等补齐管理员/用户两组按钮行（全部列非 NULL）
    PERFORM setval('db_sys_menus_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_menus), 1));

    INSERT INTO db_sys_menus (
        menu_class, menu_type, parent_id, title, name, path, component, rank,
        redirect, icon, extra_icon, enter_transition, leave_transition, active_path,
        auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag,
        show_link, show_parent, loged
    ) VALUES
        (0, 3, admin_profile_id, '修改个人资料', 'm_profile:edit', '', '', 8, '', '', '', '', '', '', '"m_profile:edit"'::jsonb, '', true, false, false, false, true, false, true),
        (0, 3, admin_profile_id, '更新头像', 'm_profile:setavatar', '', '', 9, '', '', '', '', '', '', '"m_profile:setavatar"'::jsonb, '', true, false, false, false, true, false, false),
        (0, 3, admin_profile_id, '安全日志', 'm_profile:logs', '', '', 10, '', '', '', '', '', '', '"m_profile:logs"'::jsonb, '', true, false, false, false, true, false, false),
        (1, 3, user_profile_id, '修改个人资料', 'm_myprofile:edit', '', '', 3, '', '', '', '', '', '', '"m_myprofile:edit"'::jsonb, '', true, false, false, false, true, false, true),
        (1, 3, user_profile_id, '更新头像', 'm_myprofile:setavatar', '', '', 4, '', '', '', '', '', '', '"m_myprofile:setavatar"'::jsonb, '', true, false, false, false, true, false, false),
        (1, 3, user_profile_id, '安全日志', 'm_myprofile:logs', '', '', 5, '', '', '', '', '', '', '"m_myprofile:logs"'::jsonb, '', true, false, false, false, true, false, false),
        (1, 3, user_profile_id, '修改支付密码', 'm_myprofile:paypassword', '', '', 6, '', '', '', '', '', '', '"m_myprofile:paypassword"'::jsonb, '', true, false, false, false, true, false, true)
    ON CONFLICT (name) DO NOTHING;

    -- 3. 管理员角色幂等追加 m_profile:edit / setavatar / logs
    UPDATE db_sys_role
    SET menuset = menuset || ARRAY(
        SELECT k FROM unnest(ARRAY[
            'm_profile:edit',
            'm_profile:setavatar',
            'm_profile:logs'
        ]) AS k
        WHERE NOT (k = ANY(menuset))
    )
    WHERE code IN ('r_AdminSuper', 'r_AdminSystem')
       OR 'm_profile' = ANY(menuset)
       OR 'm_profile:get' = ANY(menuset);

    -- 4. 用户角色幂等追加 m_myprofile:edit / setavatar / logs / paypassword
    UPDATE db_sys_role
    SET menuset = menuset || ARRAY(
        SELECT k FROM unnest(ARRAY[
            'm_myprofile:edit',
            'm_myprofile:setavatar',
            'm_myprofile:logs',
            'm_myprofile:paypassword'
        ]) AS k
        WHERE NOT (k = ANY(menuset))
    )
    WHERE code = 'r_UserBasic'
       OR 'm_myprofile' = ANY(menuset)
       OR 'm_myprofile:get' = ANY(menuset);
END $$;

COMMIT;
