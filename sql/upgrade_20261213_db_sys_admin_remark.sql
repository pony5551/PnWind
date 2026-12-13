-- 升级脚本：管理员表 db_sys_admin 新增 remark 列（text NOT NULL DEFAULT ''，用于记录管理员备注信息）。
-- 适用对象：已按升级前的 0001 建表的存量数据库；新建的空库直接使用最新 0001_create_tables.sql，无需执行本脚本。
--
-- 先后顺序：
--   须在已执行 upgrade_20261211_db_sys_admin_must_change_pwd.sql（db_sys_admin 已包含 must_change_pwd 列）之后、
--   启动新程序之前执行，以保证最终列序与 0001_create_tables.sql 完全一致。
--
-- 执行方式：
--   1. 无须停服务：PostgreSQL 11+ 对带常量默认值的 ADD COLUMN 为即时元数据变更，不重写表数据。
--   2. 整段放在单个事务里并设置 5 秒锁超时，前置检查不通过或等锁超时即中止回滚、什么都不改。
--   3. 使用 ADD COLUMN IF NOT EXISTS，重复执行具备幂等性。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查：确认 db_sys_admin 已存在且已完成前置结构升级（按当前会话 search_path 查找）
DO $$
BEGIN
    IF to_regclass('db_sys_admin') IS NULL THEN
        RAISE EXCEPTION '未找到表 db_sys_admin，请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;
    IF NOT EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'db_sys_admin'::regclass
          AND attname = 'must_change_pwd'
          AND attnum > 0
          AND NOT attisdropped
    ) THEN
        RAISE EXCEPTION 'db_sys_admin 尚未包含 must_change_pwd 列，请先执行 upgrade_20261211_db_sys_admin_must_change_pwd.sql。升级中止，什么都没有改';
    END IF;
END $$;

ALTER TABLE db_sys_admin ADD COLUMN IF NOT EXISTS remark text NOT NULL DEFAULT '';
COMMENT ON COLUMN db_sys_admin.remark IS '备注';

COMMIT;
