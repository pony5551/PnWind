-- 示例业务模块迁移脚本（命名空间：demo_todo）
CREATE TABLE IF NOT EXISTS db_demo_todo (
    id         bigserial    PRIMARY KEY,
    title      varchar(128) NOT NULL,
    done       boolean      NOT NULL DEFAULT false,
    owner_id   varchar(50)  NOT NULL DEFAULT '',
    created_at timestamptz  NOT NULL DEFAULT CURRENT_TIMESTAMP
);
