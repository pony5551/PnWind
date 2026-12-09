-- 升级脚本：为登录令牌表 db_sys_tokenlist 补建 created_at 索引，消除过期令牌清理引发的全表扫描与写锁竞争。
-- 适用对象：已按升级前的 0001 建表的数据库；新建的空库直接执行 0001_create_tables.sql，无需执行本脚本。
-- 脚本顺序：无前置顺序依赖；须在启动升级后的服务端程序之前或维护窗口内执行。
-- 执行方式：整段放在单个事务里并设置 5 秒锁超时，索引创建具幂等性（IF NOT EXISTS），可安全重复检查；无须停机（若业务写入繁忙导致拿锁超时则自动回滚）。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查：确认 db_sys_tokenlist 表已存在（按当前会话 search_path 查找，兼容自定义 schema）
DO $$
BEGIN
    IF to_regclass('db_sys_tokenlist') IS NULL THEN
        RAISE EXCEPTION '未找到表 db_sys_tokenlist，请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;
END $$;

CREATE INDEX IF NOT EXISTS idx_sys_tokenlist_created_at
    ON db_sys_tokenlist USING btree (created_at);

COMMIT;
