-- 升级脚本：在「系统管理」(m_sysset) 下新增纯 Tab 容器「账号与权限」(m_sysaccess)，
-- 将「管理员管理」(m_sysadmin)、「角色管理」(m_sysrole)、「部门管理」(m_sysdept)、「在线用户」(m_systokenlist)
-- 收拢为平级 Tab 子菜单（menu_type = 4），同时调整「菜单管理」(m_sysmenus) 排序为 3，
-- 并为已持有上述任一子页权限的管理端角色（parent_id = 1）幂等补齐 m_sysaccess。
--
-- 适用对象：按升级前的 0001/0002 建表的存量数据库；新建空库直接执行 0001_create_tables.sql 与 0002_seed_data.sql，无需执行本脚本。
--
-- 先后顺序：
--   排在 upgrade_20261214_admin_reset_totp.sql 及之前全部升级脚本之后；
--   与 upgrade_20261218_clean_generic_users.sql、upgrade_20261218_indexes_constraints.sql 无强先后依赖。
--
-- 执行方式：
--   1. 无须停服务：整段放在单个事务中并设置 5 秒锁超时，前置检查不通过即中止回滚、什么都不改。
--   2. 重复执行完全幂等，若存量库已存在自定义 ID 的 m_sysaccess 容器则自动复用其 ID。
--   3. 执行后在线管理员刷新页面重新拉取主菜单即可看到「账号与权限」四合一 Tab 容器。
SET client_encoding TO 'UTF8';

BEGIN;
SET LOCAL lock_timeout = '5s';

DO $$
DECLARE
    sysset_id     bigint;
    access_id     bigint;
    access_type   smallint;
    missing_names text;
    has_bad_mix   boolean;
BEGIN
    IF to_regclass('db_sys_menus') IS NULL OR to_regclass('db_sys_role') IS NULL THEN
        RAISE EXCEPTION '未找到基础系统表（db_sys_menus / db_sys_role），请先执行 0001_create_tables.sql。升级中止，什么都没有改';
    END IF;

    -- 1. 前置检查：确认顶级目录「系统管理」(m_sysset) 存在
    SELECT id INTO sysset_id
    FROM db_sys_menus
    WHERE name = 'm_sysset' AND menu_class = 0 AND menu_type = 0
    LIMIT 1;

    IF sysset_id IS NULL THEN
        RAISE EXCEPTION '未找到系统管理目录 m_sysset，请先确认已执行 0002_seed_data.sql。升级中止，什么都没有改';
    END IF;

    -- 2. 前置检查：确认四个目标子页均已存在且为管理端页面/Tab（menu_class = 0, menu_type IN (0, 4)）
    SELECT string_agg(req.name, ', ' ORDER BY req.ord) INTO missing_names
    FROM (VALUES
        (1, 'm_sysadmin'),
        (2, 'm_sysrole'),
        (3, 'm_sysdept'),
        (4, 'm_systokenlist')
    ) AS req(ord, name)
    WHERE NOT EXISTS (
        SELECT 1 FROM db_sys_menus m
        WHERE m.name = req.name AND m.menu_class = 0 AND m.menu_type IN (0, 4)
    );

    IF missing_names IS NOT NULL THEN
        RAISE EXCEPTION '缺少预期管理页面菜单（%），库状态与升级前预期不符。升级中止，什么都没有改', missing_names;
    END IF;

    -- 3. 同步菜单主键序列水位，避免后续分配 ID 时与已有行主键冲突
    PERFORM setval('db_sys_menus_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_menus), 1));

    -- 4. 幂等创建或复用纯 Tab 容器「账号与权限」(m_sysaccess)
    SELECT id, menu_type INTO access_id, access_type
    FROM db_sys_menus
    WHERE name = 'm_sysaccess' AND menu_class = 0
    LIMIT 1;

    IF access_id IS NOT NULL THEN
        IF access_type <> 0 THEN
            RAISE EXCEPTION '已存在 m_sysaccess 但 menu_type=%（预期 0），请先人工核对。升级中止，什么都没有改', access_type;
        END IF;
        -- 复用既有容器时校验其下未混挂按钮（严守纯 Tab 容器树结构）
        IF EXISTS (SELECT 1 FROM db_sys_menus WHERE parent_id = access_id AND menu_type = 3) THEN
            RAISE EXCEPTION 'm_sysaccess (id=%) 下已存在直接按钮（menu_type=3），违反纯 Tab 容器规范。升级中止，什么都没有改', access_id;
        END IF;
        UPDATE db_sys_menus
        SET parent_id   = sysset_id,
            title       = '账号与权限',
            path        = '/sysmgr/sysset/access',
            rank        = 2,
            icon        = CASE WHEN icon = '' THEN 'ri:admin-line' ELSE icon END,
            keep_alive  = true,
            show_link   = true,
            show_parent = true,
            updated_at  = CURRENT_TIMESTAMP
        WHERE id = access_id;
    ELSE
        -- 优先使用与 0002_seed_data.sql 一致的 id=18；若 18 已被存量自定义菜单占用，则交由序列分配
        IF NOT EXISTS (SELECT 1 FROM db_sys_menus WHERE id = 18) THEN
            INSERT INTO db_sys_menus (
                id, menu_class, menu_type, parent_id, title, name, path, component, rank,
                redirect, icon, extra_icon, enter_transition, leave_transition, active_path,
                auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag,
                show_link, show_parent, loged, created_at, updated_at
            ) VALUES (
                18, 0, 0, sysset_id, '账号与权限', 'm_sysaccess', '/sysmgr/sysset/access', '', 2,
                '', 'ri:admin-line', '', '', '', '',
                '""'::jsonb, '', true, true, false, false,
                true, true, false, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
            )
            RETURNING id INTO access_id;
        ELSE
            INSERT INTO db_sys_menus (
                menu_class, menu_type, parent_id, title, name, path, component, rank,
                redirect, icon, extra_icon, enter_transition, leave_transition, active_path,
                auths, frame_src, frame_loading, keep_alive, hidden_tag, fixed_tag,
                show_link, show_parent, loged, created_at, updated_at
            ) VALUES (
                0, 0, sysset_id, '账号与权限', 'm_sysaccess', '/sysmgr/sysset/access', '', 2,
                '', 'ri:admin-line', '', '', '', '',
                '""'::jsonb, '', true, true, false, false,
                true, true, false, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP
            )
            RETURNING id INTO access_id;
        END IF;
        PERFORM setval('db_sys_menus_id_seq', GREATEST((SELECT COALESCE(max(id), 1) FROM db_sys_menus), 1));
    END IF;

    -- 5. 将四个页面收拢为 m_sysaccess 下的平级 Tab 子菜单（保留各自原 id、path 与全部下挂按钮）
    UPDATE db_sys_menus
    SET menu_type = 4, parent_id = access_id, rank = 1, updated_at = CURRENT_TIMESTAMP
    WHERE name = 'm_sysadmin' AND menu_class = 0;

    UPDATE db_sys_menus
    SET menu_type = 4, parent_id = access_id, rank = 2, updated_at = CURRENT_TIMESTAMP
    WHERE name = 'm_sysrole' AND menu_class = 0;

    UPDATE db_sys_menus
    SET menu_type = 4, parent_id = access_id, rank = 3, updated_at = CURRENT_TIMESTAMP
    WHERE name = 'm_sysdept' AND menu_class = 0;

    UPDATE db_sys_menus
    SET menu_type = 4, parent_id = access_id, rank = 4, updated_at = CURRENT_TIMESTAMP
    WHERE name = 'm_systokenlist' AND menu_class = 0;

    -- 调整「菜单管理」排序紧随「账号与权限」之后（基础设置 1 / 账号与权限 2 / 菜单管理 3）
    UPDATE db_sys_menus
    SET rank = 3, updated_at = CURRENT_TIMESTAMP
    WHERE name = 'm_sysmenus' AND menu_class = 0 AND parent_id = sysset_id AND rank = 4;

    -- 6. 幂等为已持有上述任一子页权限的管理端角色（仅限 parent_id = 1）补齐 m_sysaccess，严禁污染用户角色
    UPDATE db_sys_role
    SET menuset = menuset || ARRAY['m_sysaccess']
    WHERE parent_id = 1
      AND NOT ('m_sysaccess' = ANY(menuset))
      AND (
          code IN ('r_AdminSuper', 'r_AdminSystem')
          OR menuset && ARRAY['m_sysadmin', 'm_sysrole', 'm_sysdept', 'm_systokenlist']
      );

    -- 7. 最终不变量校验：严禁任何父菜单同时混挂按钮(3)与 Tab(4)
    SELECT EXISTS (
        SELECT 1 FROM db_sys_menus
        GROUP BY parent_id
        HAVING bool_or(menu_type = 3) AND bool_or(menu_type = 4)
    ) INTO has_bad_mix;

    IF has_bad_mix THEN
        RAISE EXCEPTION '检测到菜单树存在同一父节点混挂按钮(3)与 Tab(4) 的异常数据，已回滚';
    END IF;
END $$;

COMMIT;
