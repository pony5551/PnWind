-- 升级脚本：补齐系统核心表高频查询索引、软删除友好部分唯一索引，并收敛 db_sys_menus / db_sys_dept 列的 NOT NULL DEFAULT 约束。
-- 适用对象：已按升级前的 0001_create_tables.sql 建表的存量数据库；新建空库直接执行最新版 0001_create_tables.sql，无需执行本脚本。
--
-- 变更内容：
--   1. db_sys_admin：
--      - 将全表唯一约束 db_sys_admin_username_key 升级为部分唯一索引（WHERE deleted_at IS NULL，保留同名以兼容 DupErr）；
--      - 将 totp_secret 列宽从 varchar(64) 拓宽至 varchar(255)（元数据级瞬间生效），兼容可选 AES-256-GCM 信封密文（enc:v1:...）；
--      - 新增未删除管理员部分索引：idx_db_sys_admin__dept_id、idx_db_sys_admin__phone、idx_db_sys_admin__email。
--   2. db_sys_users：
--      - 将全表唯一约束 db_sys_users_email_key / db_sys_users_phone_key 升级为部分唯一索引（WHERE deleted_at IS NULL，保留同名以兼容 DupErr）。
--   3. db_sys_logopt（保持普通非分区表）：
--      - 新增复合索引 idx_db_sys_logopt__user_id (user_type, user_id, id DESC)，加速按账号检索与个人中心安全日志查询。
--   4. db_sys_dept / db_sys_role：
--      - 新增父子查询索引 idx_db_sys_dept__parent_id、idx_db_sys_role__parent_id；
--      - 清洗 db_sys_dept 历史 NULL 文本列后收紧 NOT NULL DEFAULT ''。
--   5. db_sys_menus：
--      - 清洗历史 NULL 文本/布尔/时间列后收紧 NOT NULL DEFAULT 约束，杜绝手写 SQL 漏填导致全站菜单扫描报错。
--
-- 先后顺序：
--   排在 upgrade_20261218_clean_generic_users.sql 及之前全部升级脚本之后。
--
-- 执行方式：
--   1. 建议在维护窗口（低峰期或停服务后）执行；本脚本包裹在单个事务中并设置 5 秒锁超时，前置检查不通过立即中止回滚、什么都不改。
--   2. 全部变更均为幂等操作，重复执行安全无副作用。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查：确认 6 张核心基础表均存在于当前会话 search_path
DO $$
BEGIN
    IF to_regclass('db_sys_admin') IS NULL
       OR to_regclass('db_sys_users') IS NULL
       OR to_regclass('db_sys_role') IS NULL
       OR to_regclass('db_sys_menus') IS NULL
       OR to_regclass('db_sys_dept') IS NULL
       OR to_regclass('db_sys_logopt') IS NULL THEN
        RAISE EXCEPTION '当前 schema 缺少基础系统表（db_sys_admin/users/role/menus/dept/logopt），请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;
END $$;

-- 1. db_sys_admin：全表唯一约束 -> 软删除友好部分唯一索引（保留同名 db_sys_admin_username_key）+ 拓宽 totp_secret 列宽 + 部分业务索引
ALTER TABLE db_sys_admin ALTER COLUMN totp_secret TYPE varchar(255);
ALTER TABLE db_sys_admin DROP CONSTRAINT IF EXISTS db_sys_admin_username_key;
CREATE UNIQUE INDEX IF NOT EXISTS db_sys_admin_username_key
    ON db_sys_admin USING btree (username) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_db_sys_admin__dept_id
    ON db_sys_admin USING btree (dept_id) WHERE deleted_at IS NULL;
CREATE INDEX IF NOT EXISTS idx_db_sys_admin__phone
    ON db_sys_admin USING btree (phone) WHERE deleted_at IS NULL AND phone <> '';
CREATE INDEX IF NOT EXISTS idx_db_sys_admin__email
    ON db_sys_admin USING btree (email) WHERE deleted_at IS NULL AND email <> '';

-- 2. db_sys_users：全表唯一约束 -> 软删除友好部分唯一索引（保留同名 db_sys_users_email_key / db_sys_users_phone_key）
ALTER TABLE db_sys_users DROP CONSTRAINT IF EXISTS db_sys_users_email_key;
ALTER TABLE db_sys_users DROP CONSTRAINT IF EXISTS db_sys_users_phone_key;
CREATE UNIQUE INDEX IF NOT EXISTS db_sys_users_email_key
    ON db_sys_users USING btree (email) WHERE deleted_at IS NULL;
CREATE UNIQUE INDEX IF NOT EXISTS db_sys_users_phone_key
    ON db_sys_users USING btree (phone) WHERE deleted_at IS NULL;

-- 3. db_sys_logopt：保持普通表结构，新增按主体+倒序查询的复合索引
CREATE INDEX IF NOT EXISTS idx_db_sys_logopt__user_id
    ON db_sys_logopt USING btree (user_type, user_id, id DESC);

-- 4. db_sys_role / db_sys_dept：新增父级索引，并清洗收紧 db_sys_dept 文本列 NOT NULL DEFAULT ''
CREATE INDEX IF NOT EXISTS idx_db_sys_role__parent_id ON db_sys_role USING btree (parent_id);
CREATE INDEX IF NOT EXISTS idx_db_sys_dept__parent_id ON db_sys_dept USING btree (parent_id);

UPDATE db_sys_dept
SET principal = COALESCE(principal, ''),
    phone     = COALESCE(phone, ''),
    email     = COALESCE(email, ''),
    remark    = COALESCE(remark, '')
WHERE principal IS NULL OR phone IS NULL OR email IS NULL OR remark IS NULL;

ALTER TABLE db_sys_dept
    ALTER COLUMN principal SET DEFAULT '',
    ALTER COLUMN principal SET NOT NULL,
    ALTER COLUMN phone     SET DEFAULT '',
    ALTER COLUMN phone     SET NOT NULL,
    ALTER COLUMN email     SET DEFAULT '',
    ALTER COLUMN email     SET NOT NULL,
    ALTER COLUMN remark    SET DEFAULT '',
    ALTER COLUMN remark    SET NOT NULL;

-- 5. db_sys_menus：清洗历史 NULL 列并收紧 NOT NULL DEFAULT，防止 Go 强类型扫描遇 NULL 报错
UPDATE db_sys_menus
SET path             = COALESCE(path, ''),
    component        = COALESCE(component, ''),
    redirect         = COALESCE(redirect, ''),
    icon             = COALESCE(icon, ''),
    extra_icon       = COALESCE(extra_icon, ''),
    enter_transition = COALESCE(enter_transition, ''),
    leave_transition = COALESCE(leave_transition, ''),
    active_path      = COALESCE(active_path, ''),
    frame_src        = COALESCE(frame_src, ''),
    frame_loading    = COALESCE(frame_loading, true),
    keep_alive       = COALESCE(keep_alive, false),
    hidden_tag       = COALESCE(hidden_tag, false),
    fixed_tag        = COALESCE(fixed_tag, false),
    show_link        = COALESCE(show_link, true),
    show_parent      = COALESCE(show_parent, false),
    created_at       = COALESCE(created_at, CURRENT_TIMESTAMP),
    updated_at       = COALESCE(updated_at, CURRENT_TIMESTAMP)
WHERE path IS NULL OR component IS NULL OR redirect IS NULL OR icon IS NULL
   OR extra_icon IS NULL OR enter_transition IS NULL OR leave_transition IS NULL
   OR active_path IS NULL OR frame_src IS NULL OR frame_loading IS NULL
   OR keep_alive IS NULL OR hidden_tag IS NULL OR fixed_tag IS NULL
   OR show_link IS NULL OR show_parent IS NULL OR created_at IS NULL OR updated_at IS NULL;

ALTER TABLE db_sys_menus
    ALTER COLUMN path             SET DEFAULT '',
    ALTER COLUMN path             SET NOT NULL,
    ALTER COLUMN component        SET DEFAULT '',
    ALTER COLUMN component        SET NOT NULL,
    ALTER COLUMN redirect         SET DEFAULT '',
    ALTER COLUMN redirect         SET NOT NULL,
    ALTER COLUMN icon             SET DEFAULT '',
    ALTER COLUMN icon             SET NOT NULL,
    ALTER COLUMN extra_icon       SET DEFAULT '',
    ALTER COLUMN extra_icon       SET NOT NULL,
    ALTER COLUMN enter_transition SET DEFAULT '',
    ALTER COLUMN enter_transition SET NOT NULL,
    ALTER COLUMN leave_transition SET DEFAULT '',
    ALTER COLUMN leave_transition SET NOT NULL,
    ALTER COLUMN active_path      SET DEFAULT '',
    ALTER COLUMN active_path      SET NOT NULL,
    ALTER COLUMN frame_src        SET DEFAULT '',
    ALTER COLUMN frame_src        SET NOT NULL,
    ALTER COLUMN frame_loading    SET DEFAULT true,
    ALTER COLUMN frame_loading    SET NOT NULL,
    ALTER COLUMN keep_alive       SET DEFAULT false,
    ALTER COLUMN keep_alive       SET NOT NULL,
    ALTER COLUMN hidden_tag       SET DEFAULT false,
    ALTER COLUMN hidden_tag       SET NOT NULL,
    ALTER COLUMN fixed_tag        SET DEFAULT false,
    ALTER COLUMN fixed_tag        SET NOT NULL,
    ALTER COLUMN show_link        SET DEFAULT true,
    ALTER COLUMN show_link        SET NOT NULL,
    ALTER COLUMN show_parent      SET DEFAULT false,
    ALTER COLUMN show_parent      SET NOT NULL,
    ALTER COLUMN created_at       SET DEFAULT CURRENT_TIMESTAMP,
    ALTER COLUMN created_at       SET NOT NULL,
    ALTER COLUMN updated_at       SET DEFAULT CURRENT_TIMESTAMP,
    ALTER COLUMN updated_at       SET NOT NULL;

COMMIT;
