-- 0039_group_role.sql: 用户组携带角色（对齐 Zabbix：权限主体是用户组，用户只属于组）。
-- 用户的有效角色 = 所属组角色的最高者（admin > 其他）；users.role_id 降级为冗余展示。

ALTER TABLE user_groups ADD COLUMN IF NOT EXISTS role_id bigint REFERENCES roles(id);

-- 种子组绑角色（幂等）
UPDATE user_groups SET role_id = (SELECT id FROM roles WHERE name='admin')
WHERE name='超级管理员' AND role_id IS NULL;
UPDATE user_groups SET role_id = (SELECT id FROM roles WHERE name='viewer')
WHERE name='只读用户' AND role_id IS NULL;

-- 存量自定义组无角色 → viewer（防止权限升级）
UPDATE user_groups SET role_id = (SELECT id FROM roles WHERE name='viewer') WHERE role_id IS NULL;

-- 存量用户无组 → 按 users.role_id 补入对应种子组（admin→超级管理员，其他→只读用户）
INSERT INTO user_group_members (group_id, user_id)
SELECT g.id, u.id FROM user_groups g, users u
WHERE g.name='超级管理员' AND u.role_id = (SELECT id FROM roles WHERE name='admin')
  AND NOT EXISTS (SELECT 1 FROM user_group_members m WHERE m.group_id=g.id AND m.user_id=u.id);
INSERT INTO user_group_members (group_id, user_id)
SELECT g.id, u.id FROM user_groups g, users u
WHERE g.name='只读用户' AND u.role_id IS NOT NULL AND u.role_id <> (SELECT id FROM roles WHERE name='admin')
  AND NOT EXISTS (SELECT 1 FROM user_group_members m WHERE m.group_id=g.id AND m.user_id=u.id);
