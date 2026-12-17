-- 0037_data_scope.sql: 数据面权限（批次 2）——用户组 + 设备组/单设备授权。
-- 对齐 Zabbix：用户组承载数据权限，用户经组成员关系继承；用户可单独授权（例外）。
-- 模式取最高（rw > read），deny 优先；admin / scope_mode='all' 绕过。

-- 1) 用户组
CREATE TABLE user_groups (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text        NOT NULL UNIQUE,
    description text        NOT NULL DEFAULT '',
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- 2) 用户组成员
CREATE TABLE user_group_members (
    group_id bigint NOT NULL REFERENCES user_groups(id) ON DELETE CASCADE,
    user_id  bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    PRIMARY KEY (group_id, user_id)
);

-- 3) 数据面授权明细（主体：user / usergroup；资源：设备组 / 单设备）
CREATE TABLE data_perms (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    principal_type text   NOT NULL,               -- user | usergroup
    principal_id  bigint NOT NULL,                -- users.id / user_groups.id
    resource_type  text   NOT NULL,               -- device_group | device
    resource_id   bigint NOT NULL,                -- device_groups.id / devices.id
    mode          text   NOT NULL DEFAULT 'read', -- read | rw | deny
    UNIQUE (principal_type, principal_id, resource_type, resource_id)
);
CREATE INDEX data_perms_principal_idx ON data_perms (principal_type, principal_id);
