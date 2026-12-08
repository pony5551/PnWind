-- 管理员表 db_sys_admin 的 password、password2 列从 varchar(50) 扩展到 varchar(255)，
-- 用来存放服务端加盐后的 bcrypt 慢哈希摘要（60 字节），兼容升级前已有的 32 位哈希（登录通过后自动原地升级）。
-- 新建的库直接用 0001、0002，不用执行本脚本。和别的升级脚本没有先后关系。
--
-- 执行之前：
--   1. 不用停服务，先执行本脚本、再换新程序（新程序写入 60 字节哈希，扩列之前写不进去）
--   2. 用表的所有者账号执行；等锁最多 5 秒，等不到就报错、什么都不改
--
-- 做的事在一个事务里，中途出错什么都不改。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';
LOCK TABLE db_sys_admin IN ACCESS EXCLUSIVE MODE;

DO $$
DECLARE
    t1 regtype;
    m1 int;
    t2 regtype;
    m2 int;
    need1 boolean;
    need2 boolean;
BEGIN
    SELECT atttypid::regtype, atttypmod INTO t1, m1
    FROM pg_attribute
    WHERE attrelid = 'db_sys_admin'::regclass AND attname = 'password' AND NOT attisdropped;
    IF NOT FOUND THEN
        RAISE EXCEPTION '找不到 db_sys_admin.password 列。升级中止，什么都没有改';
    END IF;

    SELECT atttypid::regtype, atttypmod INTO t2, m2
    FROM pg_attribute
    WHERE attrelid = 'db_sys_admin'::regclass AND attname = 'password2' AND NOT attisdropped;
    IF NOT FOUND THEN
        RAISE EXCEPTION '找不到 db_sys_admin.password2 列。升级中止，什么都没有改';
    END IF;

    -- 仅对有界且小于 255 的 varchar 列执行扩容，避免误缩窄已大于 255 或 text 的列
    need1 := (t1 = 'character varying'::regtype AND m1 > 4 AND (m1 - 4) < 255);
    need2 := (t2 = 'character varying'::regtype AND m2 > 4 AND (m2 - 4) < 255);

    IF NOT need1 AND NOT need2 THEN
        RAISE EXCEPTION 'db_sys_admin 的 password、password2 已经满足 255 以上或为 text：这个库已经升级过。升级中止，什么都没有改';
    END IF;

    IF need1 THEN
        ALTER TABLE db_sys_admin ALTER COLUMN password TYPE varchar(255);
    END IF;
    IF need2 THEN
        ALTER TABLE db_sys_admin ALTER COLUMN password2 TYPE varchar(255);
    END IF;
END $$;

COMMIT;
