-- 升级说明：将通用用户底座表 db_sys_users 中的垂直金融列（pay_password、cash_balance、funds_balance、frozen_balance）
-- 及关联按钮权限（m_myprofile:paypassword）移除，回归纯粹通用的用户管理底座结构。
-- 执行顺序：排在 upgrade_20261213_account_settings.sql 及之前全部升级脚本之后。
-- 执行前注意事项：建议先停止服务进程再执行本脚本；若库中已存在非零余额或非空支付密码数据，本脚本会自动中止并回滚，请先将数据迁移到独立业务钱包表后再执行。

BEGIN;

SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    has_table   boolean;
    has_fin_col boolean;
    dirty_cnt   bigint := 0;
BEGIN
    SELECT EXISTS (
        SELECT 1 FROM information_schema.tables
        WHERE table_schema = current_schema() AND table_name = 'db_sys_users'
    ) INTO has_table;

    IF NOT has_table THEN
        RAISE EXCEPTION '当前 schema 缺少 db_sys_users 表，终止升级';
    END IF;

    -- 检查是否存在任一待移除金融列且包含非零业务数据；若有则中止，杜绝误删生产业务资产
    SELECT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'db_sys_users'
          AND column_name = 'pay_password'
    ) INTO has_fin_col;
    IF has_fin_col THEN
        EXECUTE 'SELECT COUNT(*) FROM db_sys_users WHERE pay_password <> ''''' INTO dirty_cnt;
        IF dirty_cnt > 0 THEN
            RAISE EXCEPTION 'db_sys_users.pay_password 存在 % 条非空记录，请先迁移至独立业务模块表后再执行本升级脚本', dirty_cnt;
        END IF;
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'db_sys_users'
          AND column_name = 'cash_balance'
    ) INTO has_fin_col;
    IF has_fin_col THEN
        EXECUTE 'SELECT COUNT(*) FROM db_sys_users WHERE cash_balance <> 0' INTO dirty_cnt;
        IF dirty_cnt > 0 THEN
            RAISE EXCEPTION 'db_sys_users.cash_balance 存在 % 条非零余额记录，请先迁移至独立业务模块表后再执行本升级脚本', dirty_cnt;
        END IF;
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'db_sys_users'
          AND column_name = 'funds_balance'
    ) INTO has_fin_col;
    IF has_fin_col THEN
        EXECUTE 'SELECT COUNT(*) FROM db_sys_users WHERE funds_balance <> 0' INTO dirty_cnt;
        IF dirty_cnt > 0 THEN
            RAISE EXCEPTION 'db_sys_users.funds_balance 存在 % 条非零余额记录，请先迁移至独立业务模块表后再执行本升级脚本', dirty_cnt;
        END IF;
    END IF;

    SELECT EXISTS (
        SELECT 1 FROM information_schema.columns
        WHERE table_schema = current_schema()
          AND table_name = 'db_sys_users'
          AND column_name = 'frozen_balance'
    ) INTO has_fin_col;
    IF has_fin_col THEN
        EXECUTE 'SELECT COUNT(*) FROM db_sys_users WHERE frozen_balance <> 0' INTO dirty_cnt;
        IF dirty_cnt > 0 THEN
            RAISE EXCEPTION 'db_sys_users.frozen_balance 存在 % 条非零冻结金额记录，请先迁移至独立业务模块表后再执行本升级脚本', dirty_cnt;
        END IF;
    END IF;
END $$;

-- 清理通用用户表中的金融列（幂等）
ALTER TABLE db_sys_users
    DROP COLUMN IF EXISTS pay_password,
    DROP COLUMN IF EXISTS cash_balance,
    DROP COLUMN IF EXISTS funds_balance,
    DROP COLUMN IF EXISTS frozen_balance;

-- 移除已拆出的支付密码菜单按钮权限，并从角色 menuset 与在线令牌中同步剔除该权限键
DELETE FROM db_sys_menus WHERE name = 'm_myprofile:paypassword';
UPDATE db_sys_role
   SET menuset = array_remove(menuset, 'm_myprofile:paypassword')
 WHERE 'm_myprofile:paypassword' = ANY(menuset);
UPDATE db_sys_tokenlist
   SET menuset = array_remove(menuset, 'm_myprofile:paypassword')
 WHERE 'm_myprofile:paypassword' = ANY(menuset);

COMMIT;
