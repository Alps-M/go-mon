-- 0038_seed_superuser_group.sql: 种子用户组——超级管理员（全设备 rw）与只读组（全设备 read）。
-- 对齐 Zabbix：启用时默认带"超级管理员"组；admin 用户归入超级管理员组。
-- 幂等：按名称不存在才插入。

INSERT INTO user_groups (name, description)
SELECT '超级管理员', '全部设备的读写权限（admin 角色用户默认所属）'
WHERE NOT EXISTS (SELECT 1 FROM user_groups WHERE name = '超级管理员');

INSERT INTO user_groups (name, description)
SELECT '只读用户', '全部设备的只读权限（viewer 角色用户默认所属）'
WHERE NOT EXISTS (SELECT 1 FROM user_groups WHERE name = '只读用户');

-- admin 加入超级管理员组（幂等）
INSERT INTO user_group_members (group_id, user_id)
SELECT g.id, u.id FROM user_groups g, users u
WHERE g.name = '超级管理员' AND u.role_id = (SELECT id FROM roles WHERE name = 'admin')
  AND NOT EXISTS (SELECT 1 FROM user_group_members m WHERE m.group_id = g.id AND m.user_id = u.id);

-- 非 admin 存量用户（无组）补入只读组，避免升级后不可见设备
INSERT INTO user_group_members (group_id, user_id)
SELECT g.id, u.id FROM user_groups g, users u
WHERE g.name = '只读用户'
  AND u.role_id <> (SELECT id FROM roles WHERE name = 'admin')
  AND NOT EXISTS (SELECT 1 FROM user_group_members m WHERE m.group_id = g.id AND m.user_id = u.id);

-- 组数据权限：超级管理员 = 全部设备组 rw；只读组 = 全部设备组 read
INSERT INTO data_perms (principal_type, principal_id, resource_type, resource_id, mode)
SELECT 'usergroup', g.id, 'device_group', dg.id, 'rw'
FROM user_groups g CROSS JOIN device_groups dg
WHERE g.name = '超级管理员'
  AND NOT EXISTS (SELECT 1 FROM data_perms p WHERE p.principal_type='usergroup' AND p.principal_id=g.id AND p.resource_type='device_group' AND p.resource_id=dg.id);

INSERT INTO data_perms (principal_type, principal_id, resource_type, resource_id, mode)
SELECT 'usergroup', g.id, 'device_group', dg.id, 'read'
FROM user_groups g CROSS JOIN device_groups dg
WHERE g.name = '只读用户'
  AND NOT EXISTS (SELECT 1 FROM data_perms p WHERE p.principal_type='usergroup' AND p.principal_id=g.id AND p.resource_type='device_group' AND p.resource_id=dg.id);
