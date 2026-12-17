-- 0023_rbac.sql: 权限管理系统（功能层 RBAC + 数据面 scope 字段）。
-- 设计文档：docs/security/RBAC_DESIGN.md

-- 1) 角色表（permissions 为权限点数组；"*"=全部）
CREATE TABLE roles (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name        text        NOT NULL UNIQUE,
    description text        NOT NULL DEFAULT '',
    permissions jsonb       NOT NULL DEFAULT '[]'::jsonb,
    builtin     boolean     NOT NULL DEFAULT false,
    created_at  timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now()
);

-- 2) 内置三角色
INSERT INTO roles (name, description, permissions, builtin) VALUES
('admin', '系统管理员：全部权限（含用户管理与系统设置）',
 '["*"]'::jsonb, true),
('operator', '运维工程师：监控业务全操作（无用户管理与系统设置）',
 '["devices:read","devices:manage","templates:read","templates:manage","alerts:read","alerts:manage","reports:send","agents:read","agents:manage","groups:read","groups:manage","macros:read","macros:manage","discovery:manage","logs:read"]'::jsonb, true),
('viewer', '只读：全部监控数据查看',
 '["devices:read","templates:read","alerts:read","reports:send","agents:read","groups:read","macros:read","logs:read"]'::jsonb, true);

-- 3) users 扩展
ALTER TABLE users ADD COLUMN role_id bigint REFERENCES roles(id);
ALTER TABLE users ADD COLUMN disabled boolean NOT NULL DEFAULT false;
ALTER TABLE users ADD COLUMN scope_mode text NOT NULL DEFAULT 'all'; -- all | groups

-- 4) 数据面授权明细（group_id NULL=未分组设备虚拟组）
CREATE TABLE user_device_perms (
    user_id  bigint NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    group_id bigint REFERENCES device_groups(id) ON DELETE CASCADE,
    mode     text   NOT NULL DEFAULT 'read', -- read | rw
    PRIMARY KEY (user_id, group_id)
);
-- NULL 组的唯一性由表达式唯一索引保证（PG 的 UNIQUE 视 NULL 互不相等）
CREATE UNIQUE INDEX user_device_perms_null_group_idx
    ON user_device_perms (user_id) WHERE group_id IS NULL;

-- 5) 存量用户迁移：唯一 admin 账号 → admin 角色，其余 → viewer
UPDATE users SET role_id = (SELECT id FROM roles WHERE name = 'admin')
WHERE NOT EXISTS (SELECT 1 FROM users u2 WHERE u2.id < users.id); -- 最早的账号视为管理员
UPDATE users SET role_id = (SELECT id FROM roles WHERE name = 'viewer')
WHERE role_id IS NULL;
