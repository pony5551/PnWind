-- 升级脚本：引入双用户/双菜单分组隔离与登录增强（LDAP/OIDC/TOTP/受信浏览器/个人中心）。
-- 适用对象：已按升级前的 0001/0002 建表的数据库；新建的空库直接执行 0001_create_tables.sql 与 0002_seed_data.sql，无需执行本脚本。
-- 脚本顺序：与 upgrade_20261208_db_sys_admin.sql、upgrade_20261208_db_sys_menus.sql 无强先后依赖；须在启动升级后的服务端程序之前执行。
-- 执行方式：整段放在单个事务里并设置 5 秒锁超时，全部表结构、索引、菜单与角色变更均具幂等性，可安全重复检查；无须停机（若业务写入繁忙导致拿锁超时则自动回滚）。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查：确认核心系统表已存在（按当前会话 search_path 查找，兼容自定义 schema）
DO $$
BEGIN
    IF to_regclass('db_sys_admin') IS NULL
       OR to_regclass('db_sys_menus') IS NULL
       OR to_regclass('db_sys_role') IS NULL THEN
        RAISE EXCEPTION '未找到基础系统表（db_sys_admin / db_sys_menus / db_sys_role），请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;
END $$;

-- 1. db_sys_admin 补齐两步验证与外部认证来源列及部分唯一索引
ALTER TABLE db_sys_admin ADD COLUMN IF NOT EXISTS totp_secret varchar(64)  NOT NULL DEFAULT '';
ALTER TABLE db_sys_admin ADD COLUMN IF NOT EXISTS auth_src    varchar(16)  NOT NULL DEFAULT '';
ALTER TABLE db_sys_admin ADD COLUMN IF NOT EXISTS ext_id      varchar(255) NOT NULL DEFAULT '';
CREATE UNIQUE INDEX IF NOT EXISTS idx_db_sys_admin__auth_src_ext_id
    ON db_sys_admin USING btree (auth_src, ext_id) WHERE ext_id <> '';
COMMENT ON COLUMN db_sys_admin.totp_secret IS '两步验证的密钥（base32），空串表示没有开';
COMMENT ON COLUMN db_sys_admin.auth_src IS '账号的来源：空串本地，ldap，oidc';
COMMENT ON COLUMN db_sys_admin.ext_id IS '外部账号的标识：LDAP 的 DN、OIDC 的 sub';

-- 2. 新建受信浏览器表 db_sys_trusted
CREATE SEQUENCE IF NOT EXISTS db_sys_trusted_id_seq START WITH 1 INCREMENT BY 1 MINVALUE 1 MAXVALUE 9223372036854775807 CACHE 1;
CREATE TABLE IF NOT EXISTS db_sys_trusted (
    id           bigint       NOT NULL DEFAULT nextval('db_sys_trusted_id_seq'),
    user_id      varchar(50)  NOT NULL,
    token_hash   varchar(64)  NOT NULL,
    name         varchar(100) NOT NULL DEFAULT '',
    ip           varchar(100) NOT NULL DEFAULT '',
    created_at   timestamptz  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    last_used_at timestamptz  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    expires_at   timestamptz  NOT NULL,
    CONSTRAINT db_sys_trusted_pkey PRIMARY KEY (id),
    CONSTRAINT db_sys_trusted_token_hash_key UNIQUE (token_hash)
);
ALTER SEQUENCE db_sys_trusted_id_seq OWNED BY db_sys_trusted.id;
CREATE INDEX IF NOT EXISTS idx_db_sys_trusted__user_id ON db_sys_trusted USING btree (user_id);
CREATE INDEX IF NOT EXISTS idx_db_sys_trusted__expires_at ON db_sys_trusted USING btree (expires_at);
COMMENT ON TABLE db_sys_trusted IS '受信浏览器（两步验证）';
COMMENT ON COLUMN db_sys_trusted.user_id IS '用户id';
COMMENT ON COLUMN db_sys_trusted.token_hash IS 'cookie 里随机值的 sha256';
COMMENT ON COLUMN db_sys_trusted.name IS '浏览器和系统';
COMMENT ON COLUMN db_sys_trusted.ip IS '登记时的ip';
COMMENT ON COLUMN db_sys_trusted.created_at IS '登记时间';
COMMENT ON COLUMN db_sys_trusted.last_used_at IS '最近一次免验证码登录的时间';
COMMENT ON COLUMN db_sys_trusted.expires_at IS '到期时间';

-- 3. db_sys_menus 补齐菜单分组列（既有管理菜单行自动归入 menu_class = 0）
ALTER TABLE db_sys_menus ADD COLUMN IF NOT EXISTS menu_class smallint NOT NULL DEFAULT 0;
COMMENT ON COLUMN db_sys_menus.menu_class IS '菜单分组：0=管理菜单，1=用户菜单';

-- 4. 补齐管理员个人中心（menu_class = 0）与用户个人中心（menu_class = 1）菜单及按钮，以及默认角色权限
DO $$
DECLARE
    admin_profile_id bigint;
    user_profile_id  bigint;
    user_role_parent bigint;
BEGIN
    -- 先同步序列，避免已有自定义数据导致 nextval 与现有主键冲突
    PERFORM setval('db_sys_menus_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_menus), 1));
    PERFORM setval('db_sys_role_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_role), 1));

    -- 4.1 管理员个人中心（m_profile）及 6 个按钮
    INSERT INTO db_sys_menus (menu_class, menu_type, parent_id, title, name, path, component, rank, redirect, icon, extra_icon, enter_transition, leave_transition, active_path, auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag, show_link, show_parent, loged)
    VALUES (0, 0, 0, '个人中心', 'm_profile', '/sysauth/profile/index', '', 100, '', 'ri:user-settings-line', '', '', '', '', '""'::jsonb, '', true, true, false, false, true, false, false)
    ON CONFLICT (name) DO NOTHING;

    SELECT id INTO admin_profile_id FROM db_sys_menus WHERE name = 'm_profile';

    INSERT INTO db_sys_menus (menu_class, menu_type, parent_id, title, name, path, component, rank, redirect, icon, extra_icon, enter_transition, leave_transition, active_path, auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag, show_link, show_parent, loged) VALUES
        (0, 3, admin_profile_id, '查看资料', 'm_profile:get', '', '', 1, '', '', '', '', '', '', '"m_profile:get"'::jsonb, '', true, false, false, false, true, false, false),
        (0, 3, admin_profile_id, '生成两步验证密钥', 'm_profile:totpsetup', '', '', 2, '', '', '', '', '', '', '"m_profile:totpsetup"'::jsonb, '', true, false, false, false, true, false, false),
        (0, 3, admin_profile_id, '开启两步验证', 'm_profile:totpenable', '', '', 3, '', '', '', '', '', '', '"m_profile:totpenable"'::jsonb, '', true, false, false, false, true, false, true),
        (0, 3, admin_profile_id, '关闭两步验证', 'm_profile:totpdisable', '', '', 4, '', '', '', '', '', '', '"m_profile:totpdisable"'::jsonb, '', true, false, false, false, true, false, true),
        (0, 3, admin_profile_id, '受信浏览器列表', 'm_profile:trustedlist', '', '', 5, '', '', '', '', '', '', '"m_profile:trustedlist"'::jsonb, '', true, false, false, false, true, false, false),
        (0, 3, admin_profile_id, '移除受信浏览器', 'm_profile:trusteddel', '', '', 6, '', '', '', '', '', '', '"m_profile:trusteddel"'::jsonb, '', true, false, false, false, true, false, true)
    ON CONFLICT (name) DO NOTHING;

    -- 4.2 用户个人中心（m_myprofile）及 2 个按钮
    INSERT INTO db_sys_menus (menu_class, menu_type, parent_id, title, name, path, component, rank, redirect, icon, extra_icon, enter_transition, leave_transition, active_path, auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag, show_link, show_parent, loged)
    VALUES (1, 0, 0, '个人中心', 'm_myprofile', '/sysuser/myprofile/index', '', 100, '', 'ri:user-settings-line', '', '', '', '', '""'::jsonb, '', true, true, false, false, true, false, false)
    ON CONFLICT (name) DO NOTHING;

    SELECT id INTO user_profile_id FROM db_sys_menus WHERE name = 'm_myprofile';

    INSERT INTO db_sys_menus (menu_class, menu_type, parent_id, title, name, path, component, rank, redirect, icon, extra_icon, enter_transition, leave_transition, active_path, auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag, show_link, show_parent, loged) VALUES
        (1, 3, user_profile_id, '查看资料', 'm_myprofile:get', '', '', 1, '', '', '', '', '', '', '"m_myprofile:get"'::jsonb, '', true, false, false, false, true, false, false),
        (1, 3, user_profile_id, '修改登录密码', 'm_myprofile:password', '', '', 2, '', '', '', '', '', '', '"m_myprofile:password"'::jsonb, '', true, false, false, false, true, false, true)
    ON CONFLICT (name) DO NOTHING;

    -- 4.3 为 r_AdminSuper 与 r_AdminSystem 幂等追加管理员个人中心权限键
    UPDATE db_sys_role
    SET menuset = menuset || ARRAY(
        SELECT k FROM unnest(ARRAY[
            'm_profile',
            'm_profile:get',
            'm_profile:totpsetup',
            'm_profile:totpenable',
            'm_profile:totpdisable',
            'm_profile:trustedlist',
            'm_profile:trusteddel'
        ]) AS k
        WHERE NOT (k = ANY(menuset))
    )
    WHERE code IN ('r_AdminSuper', 'r_AdminSystem');

    -- 4.4 补齐普通用户基础角色 r_UserBasic
    SELECT COALESCE((SELECT id FROM db_sys_role WHERE code = 'r_Users'), 0) INTO user_role_parent;
    INSERT INTO db_sys_role (parent_id, name, code, sort, status, remark, menuset)
    VALUES (user_role_parent, '普通用户', 'r_UserBasic', 4, 1, '用户登录后的基本权限', ARRAY['m_myprofile', 'm_myprofile:get', 'm_myprofile:password'])
    ON CONFLICT (code) DO NOTHING;
END $$;

COMMIT;
