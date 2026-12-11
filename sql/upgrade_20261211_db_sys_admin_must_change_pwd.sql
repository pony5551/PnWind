-- 升级脚本：管理员表 db_sys_admin 新增 must_change_pwd 列（是否必须修改初始默认密码），
-- 用于在超管登录进入后台调用 getmainmenu 时返回安全提示，并在超管重置登录密码后自动清除。
-- 适用对象：已按升级前的 0001/0002 建表的存量数据库；新建的空库直接使用最新 0001_create_tables.sql 与 0002_seed_data.sql，无需执行本脚本。
--
-- 先后顺序：
--   须在已执行 upgrade_20261208_db_sys_admin.sql 与 upgrade_20261208_dual_user_auth.sql 之后、启动新程序之前执行。
--
-- 执行之前：
--   1. 先停服务：PostgreSQL 不支持在表中间插列，为与 0001_create_tables.sql 保持列序一致（must_change_pwd 紧邻 password2 之后），
--      本脚本需对 db_sys_admin 加 ACCESS EXCLUSIVE 锁并在单事务内重建表；锁超时设为 5 秒，等不到即中止回滚、什么都不改。
--   2. 用表的所有者账号（服务连库的账号）执行，且 search_path 首位须为表所在的 schema。
--   3. 重建无法自动带过的表级附加对象（给别的角色授过的表/列权限、触发器、行级安全开关或策略、外键引用、建表脚本以外的约束、
--      扩展统计、发布、存储参数）会在前置检查时中止并提示；如有请先处理，升级完成后再恢复。
--
-- 做的事都在一个事务里，任一校验不通过或行级核对不一致即中止回滚，什么都不改：
--   1. 前置幂等与列集合检查：确认 must_change_pwd 尚未存在且原表为预期 21 列结构；
--   2. 原表改名让位 → 按最新 0001_create_tables.sql 列序新建 db_sys_admin；
--   3. 原样迁移全部数据，并对 user_id = 'superadmin' 且 password 仍等于 0002_seed_data.sql 初始种子 bcrypt 摘要的行回填 must_change_pwd = true，其余为 false；
--   4. 核对表所有者、schema、行数与除 must_change_pwd 外所有列逐行一致后，转移序列归属、删除临时表、重建主键/唯一约束/部分唯一索引与注释。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

-- 前置检查 1：确认表存在且临时改名目标未被占用
DO $$
BEGIN
    IF to_regclass('db_sys_admin') IS NULL THEN
        RAISE EXCEPTION '未找到表 db_sys_admin，请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;
    IF to_regclass('db_sys_admin_bak') IS NOT NULL THEN
        RAISE EXCEPTION '库里已经存在 db_sys_admin_bak（脚本需用该名字暂存原表）。升级中止，什么都没有改';
    END IF;
END $$;

LOCK TABLE db_sys_admin IN ACCESS EXCLUSIVE MODE;

-- 前置检查 2：列存在性幂等检查、原表列集合检查、密码列宽保护、序列与附加对象检查
DO $$
DECLARE
    cols text;
    t1   regtype;
    m1   int;
    t2   regtype;
    m2   int;
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_attribute
        WHERE attrelid = 'db_sys_admin'::regclass
          AND attname = 'must_change_pwd'
          AND attnum > 0
          AND NOT attisdropped
    ) THEN
        RAISE EXCEPTION 'db_sys_admin 已经有 must_change_pwd 这一列：这个库已经升级过，或者已按最新 0001_create_tables.sql 建表。升级中止，什么都没有改';
    END IF;

    SELECT string_agg(a.attname, ',' ORDER BY a.attname COLLATE "C") INTO cols
    FROM pg_attribute a
    WHERE a.attrelid = 'db_sys_admin'::regclass AND a.attnum > 0 AND NOT a.attisdropped;

    IF cols IS DISTINCT FROM 'auth_src,avatar,created_at,created_ip,deleted_at,dept_id,email,ext_id,gender,id,last_login_at,last_login_ip,password,password2,phone,real_name,roles,status,totp_secret,user_id,username' THEN
        RAISE EXCEPTION 'db_sys_admin 的列集合与升级前预期不一致（当前列：%），请先确认已执行 upgrade_20261208_db_sys_admin.sql 与 upgrade_20261208_dual_user_auth.sql。升级中止，什么都没有改', cols;
    END IF;

    -- 防止误缩窄已被手工扩宽到大于 255 或 text 的密码列
    SELECT atttypid::regtype, atttypmod INTO t1, m1
    FROM pg_attribute
    WHERE attrelid = 'db_sys_admin'::regclass AND attname = 'password' AND NOT attisdropped;
    SELECT atttypid::regtype, atttypmod INTO t2, m2
    FROM pg_attribute
    WHERE attrelid = 'db_sys_admin'::regclass AND attname = 'password2' AND NOT attisdropped;
    IF t1 = 'text'::regtype OR (t1 = 'character varying'::regtype AND (m1 < 0 OR (m1 - 4) > 255))
       OR t2 = 'text'::regtype OR (t2 = 'character varying'::regtype AND (m2 < 0 OR (m2 - 4) > 255)) THEN
        RAISE EXCEPTION 'db_sys_admin.password 或 password2 类型宽于 varchar(255)，重建会导致缩窄。升级中止，什么都没有改';
    END IF;

    IF pg_get_serial_sequence('db_sys_admin', 'id') IS NULL
       OR pg_get_serial_sequence('db_sys_admin', 'id')::regclass IS DISTINCT FROM to_regclass('db_sys_admin_id_seq') THEN
        RAISE EXCEPTION 'db_sys_admin.id 使用的不是序列 db_sys_admin_id_seq。升级中止，什么都没有改';
    END IF;

    IF EXISTS (SELECT 1 FROM pg_class c, aclexplode(c.relacl) a WHERE c.oid = 'db_sys_admin'::regclass AND a.grantee <> c.relowner)
       OR EXISTS (SELECT 1 FROM pg_attribute a, aclexplode(a.attacl) e WHERE a.attrelid = 'db_sys_admin'::regclass)
       OR EXISTS (SELECT 1 FROM pg_class c WHERE c.oid = 'db_sys_admin'::regclass AND (c.relrowsecurity OR c.reloptions IS NOT NULL))
       OR EXISTS (SELECT 1 FROM pg_policy p WHERE p.polrelid = 'db_sys_admin'::regclass)
       OR EXISTS (SELECT 1 FROM pg_trigger g WHERE g.tgrelid = 'db_sys_admin'::regclass AND NOT g.tgisinternal)
       OR EXISTS (SELECT 1 FROM pg_constraint k WHERE k.conrelid = 'db_sys_admin'::regclass AND k.contype <> 'n'
                    AND k.conname NOT IN ('db_sys_admin_pkey', 'db_sys_admin_user_id_key', 'db_sys_admin_username_key'))
       OR EXISTS (SELECT 1 FROM pg_constraint k WHERE k.confrelid = 'db_sys_admin'::regclass)
       OR EXISTS (SELECT 1 FROM pg_statistic_ext s WHERE s.stxrelid = 'db_sys_admin'::regclass)
       OR EXISTS (SELECT 1 FROM pg_publication_rel r WHERE r.prrelid = 'db_sys_admin'::regclass) THEN
        RAISE EXCEPTION 'db_sys_admin 上存在重建带不过去的对象（额外权限、触发器、行级安全、外键引用、额外约束、扩展统计、发布或存储参数）：请先处理后再执行。升级中止，什么都没有改';
    END IF;
END $$;

ALTER TABLE db_sys_admin RENAME TO db_sys_admin_bak;

-- 按最新 0001_create_tables.sql 列序建表（must_change_pwd 紧邻 password2 之后）；
-- 主键、唯一约束与部分唯一索引待删除临时表释放名称后统一重建
CREATE TABLE db_sys_admin (
    id              bigint       NOT NULL DEFAULT nextval('db_sys_admin_id_seq'),
    user_id         varchar(50)  NOT NULL,
    username        varchar(100) NOT NULL,
    password        varchar(255) NOT NULL,
    password2       varchar(255) NOT NULL DEFAULT '',
    must_change_pwd boolean      NOT NULL DEFAULT false,
    real_name       varchar(100) NOT NULL DEFAULT '',
    gender          smallint     NOT NULL DEFAULT -1,
    avatar          text         NOT NULL DEFAULT '',
    phone           varchar(50)  NOT NULL DEFAULT '',
    email           varchar(100) NOT NULL DEFAULT '',
    dept_id         bigint       NOT NULL DEFAULT 0,
    roles           text[]       NOT NULL DEFAULT '{}',
    status          integer      NOT NULL DEFAULT 0,
    last_login_ip   varchar(100) NOT NULL DEFAULT '',
    last_login_at   timestamptz,
    created_ip      varchar(100) NOT NULL,
    created_at      timestamptz  NOT NULL DEFAULT CURRENT_TIMESTAMP,
    deleted_at      timestamptz,
    totp_secret     varchar(64)  NOT NULL DEFAULT '',
    auth_src        varchar(16)  NOT NULL DEFAULT '',
    ext_id          varchar(255) NOT NULL DEFAULT ''
);

-- 迁移数据：superadmin 若仍使用 0002_seed_data.sql 中的初始种子 bcrypt 摘要则回填 must_change_pwd = true，其余为 false
INSERT INTO db_sys_admin (
    id, user_id, username, password, password2, must_change_pwd,
    real_name, gender, avatar, phone, email, dept_id, roles, status,
    last_login_ip, last_login_at, created_ip, created_at, deleted_at,
    totp_secret, auth_src, ext_id
)
SELECT
    id, user_id, username, password, password2,
    (user_id = 'superadmin' AND password = '$2a$12$Qn6uyLPVcoNtmOJqLWNUhO4rkocyDpwypSVP./Fsc0weymQayD1aG'),
    real_name, gender, avatar, phone, email, dept_id, roles, status,
    last_login_ip, last_login_at, created_ip, created_at, deleted_at,
    totp_secret, auth_src, ext_id
FROM db_sys_admin_bak
ORDER BY id;

-- 核对：所有者与 schema 一致、行数一致、除 must_change_pwd 外每行每列内容完全一致
DO $$
DECLARE
    n_bak  bigint;
    n_new  bigint;
    n_diff bigint;
BEGIN
    IF EXISTS (
        SELECT 1 FROM pg_class o, pg_class n
        WHERE o.oid = 'db_sys_admin_bak'::regclass AND n.oid = 'db_sys_admin'::regclass
          AND (o.relowner <> n.relowner OR o.relnamespace <> n.relnamespace)
    ) THEN
        RAISE EXCEPTION 'db_sys_admin 新建表的所有者或 schema 与原表不一致：请用表的所有者账号执行，并确保 search_path 首位为原表所在 schema。升级中止，什么都没有改';
    END IF;
    SELECT count(*) INTO n_bak FROM db_sys_admin_bak;
    SELECT count(*) INTO n_new FROM db_sys_admin;
    SELECT count(*) INTO n_diff
    FROM db_sys_admin_bak o FULL JOIN db_sys_admin n USING (id)
    WHERE to_jsonb(o) IS DISTINCT FROM (to_jsonb(n) - 'must_change_pwd');
    IF n_bak <> n_new OR n_diff <> 0 THEN
        RAISE EXCEPTION 'db_sys_admin 数据核对不一致（原表 % 行，新表 % 行，差异 % 行）。升级中止，什么都没有改', n_bak, n_new, n_diff;
    END IF;
END $$;

ALTER SEQUENCE db_sys_admin_id_seq OWNED BY db_sys_admin.id;
DROP TABLE db_sys_admin_bak;

ALTER TABLE db_sys_admin
    ADD CONSTRAINT db_sys_admin_pkey PRIMARY KEY (id),
    ADD CONSTRAINT db_sys_admin_user_id_key UNIQUE (user_id),
    ADD CONSTRAINT db_sys_admin_username_key UNIQUE (username);
CREATE UNIQUE INDEX idx_db_sys_admin__auth_src_ext_id ON db_sys_admin USING btree (auth_src, ext_id) WHERE ext_id <> '';

COMMENT ON TABLE db_sys_admin IS '管理员';
COMMENT ON COLUMN db_sys_admin.user_id IS '用户id';
COMMENT ON COLUMN db_sys_admin.username IS '登录名';
COMMENT ON COLUMN db_sys_admin.password IS '密码';
COMMENT ON COLUMN db_sys_admin.password2 IS '二次密码，空串表示等同登录密码';
COMMENT ON COLUMN db_sys_admin.must_change_pwd IS '是否必须修改初始默认密码（true 时在主菜单接口返回安全提示）';
COMMENT ON COLUMN db_sys_admin.real_name IS '真实姓名';
COMMENT ON COLUMN db_sys_admin.gender IS '性别';
COMMENT ON COLUMN db_sys_admin.avatar IS '头像';
COMMENT ON COLUMN db_sys_admin.phone IS '手机号';
COMMENT ON COLUMN db_sys_admin.email IS '邮箱';
COMMENT ON COLUMN db_sys_admin.dept_id IS '部门id';
COMMENT ON COLUMN db_sys_admin.roles IS '角色编码';
COMMENT ON COLUMN db_sys_admin.status IS '状态：1 启用，0 停用，-1 禁用，-2 冻结';
COMMENT ON COLUMN db_sys_admin.last_login_ip IS '最近一次登录的ip';
COMMENT ON COLUMN db_sys_admin.last_login_at IS '最近一次登录的时间';
COMMENT ON COLUMN db_sys_admin.created_ip IS '创建时的ip';
COMMENT ON COLUMN db_sys_admin.created_at IS '创建时间';
COMMENT ON COLUMN db_sys_admin.deleted_at IS '删除时间，NULL 表示没有删除';
COMMENT ON COLUMN db_sys_admin.totp_secret IS '两步验证的密钥（base32），空串表示没有开';
COMMENT ON COLUMN db_sys_admin.auth_src IS '账号的来源：空串本地，ldap，oidc';
COMMENT ON COLUMN db_sys_admin.ext_id IS '外部账号的标识：LDAP 的 DN、OIDC 的 sub';

ANALYZE db_sys_admin;

COMMIT;
