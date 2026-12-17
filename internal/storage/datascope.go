package storage

// datascope.go：数据面权限——用户组、组成员、授权明细与有效权限解析。
// 对齐 Zabbix：
//   - 用户组承载数据权限，用户经组成员关系继承
//   - 用户可单独授权（例外覆盖）
//   - 资源两级：设备组（整组）与单设备
//   - 模式取最高（rw > read），deny 优先短路
import (
	"context"
	"fmt"
	"time"

	"go-mon/internal/domain"
)

// UserGroup 是一个用户组（携带角色：组内用户的功能权限由组角色决定，对齐 Zabbix）。
type UserGroup struct {
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	RoleID      *int64    `json:"role_id"` // 组角色（功能层权限）
	Role        string    `json:"role"`    // 冗余展示
	UserCount   int       `json:"user_count,omitempty"` // 列表展示（成员数）
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// DataPerm 是一条数据面授权明细。
type DataPerm struct {
	ID           int64  `json:"id"`
	PrincipalType string `json:"principal_type"` // user | usergroup
	PrincipalID  int64  `json:"principal_id"`
	ResourceType string `json:"resource_type"` // device_group | device
	ResourceID   int64  `json:"resource_id"`
	Mode         string `json:"mode"` // read | rw | deny
}

// 数据面权限模式常量。
const (
	DataModeRead = "read"
	DataModeRW   = "rw"
	DataModeDeny = "deny"
)

// ---- 用户组 CRUD ----

// ListUserGroups 返回全部用户组（含成员数）。
func (s *Store) ListUserGroups(ctx context.Context) ([]UserGroup, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT g.id, g.name, g.description, g.role_id, COALESCE(r.name, 'viewer'), g.created_at, g.updated_at,
		       (SELECT count(*) FROM user_group_members m WHERE m.group_id = g.id) AS user_count
		FROM user_groups g LEFT JOIN roles r ON r.id = g.role_id
		ORDER BY g.id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list user groups: %w", err)
	}
	defer rows.Close()
	var out []UserGroup
	for rows.Next() {
		var g UserGroup
		if err := rows.Scan(&g.ID, &g.Name, &g.Description, &g.RoleID, &g.Role, &g.CreatedAt, &g.UpdatedAt, &g.UserCount); err != nil {
			return nil, fmt.Errorf("storage: scan user group: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CreateUserGroup 创建用户组（含组角色）。
func (s *Store) CreateUserGroup(ctx context.Context, name, description string, roleID int64) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO user_groups (name, description, role_id) VALUES ($1, $2, $3) RETURNING id
	`, name, description, roleID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create user group: %w", err)
	}
	return id, nil
}

// UpdateUserGroup 更新用户组（含组角色）。
func (s *Store) UpdateUserGroup(ctx context.Context, id int64, name, description string, roleID *int64) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE user_groups SET name=$2, description=$3,
			role_id = CASE WHEN $4::bigint IS NULL THEN role_id ELSE $4::bigint END,
			updated_at=now()
		WHERE id=$1
	`, id, name, description, roleID)
	if err != nil {
		return fmt.Errorf("storage: update user group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUserGroup 删除用户组（成员与授权明细级联）。
func (s *Store) DeleteUserGroup(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM user_groups WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete user group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- 成员管理 ----

// ListUserGroupMembers 返回组成员 ID 列表。
func (s *Store) ListUserGroupMembers(ctx context.Context, groupID int64) ([]int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT user_id FROM user_group_members WHERE group_id=$1 ORDER BY user_id`, groupID)
	if err != nil {
		return nil, fmt.Errorf("storage: list group members: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan member: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// SetUserGroupMembers 整批替换组成员。
func (s *Store) SetUserGroupMembers(ctx context.Context, groupID int64, userIDs []int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin set members: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM user_group_members WHERE group_id=$1`, groupID); err != nil {
		return fmt.Errorf("storage: clear members: %w", err)
	}
	for _, uid := range userIDs {
		if _, err := tx.Exec(ctx,
			`INSERT INTO user_group_members (group_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
			groupID, uid); err != nil {
			return fmt.Errorf("storage: insert member %d: %w", uid, err)
		}
	}
	return tx.Commit(ctx)
}

// ListUserGroupsOfUser 返回用户所属的用户组 ID 集合。
func (s *Store) ListUserGroupsOfUser(ctx context.Context, userID int64) ([]int64, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT group_id FROM user_group_members WHERE user_id=$1`, userID)
	if err != nil {
		return nil, fmt.Errorf("storage: list user's groups: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan user's group: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// ---- 授权明细 ----

// ListDataPerms 返回某主体的授权明细（principal_type+principal_id 定位）。
func (s *Store) ListDataPerms(ctx context.Context, principalType string, principalID int64) ([]DataPerm, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, principal_type, principal_id, resource_type, resource_id, mode
		FROM data_perms
		WHERE principal_type=$1 AND principal_id=$2
		ORDER BY resource_type, resource_id
	`, principalType, principalID)
	if err != nil {
		return nil, fmt.Errorf("storage: list data perms: %w", err)
	}
	defer rows.Close()
	var out []DataPerm
	for rows.Next() {
		var p DataPerm
		if err := rows.Scan(&p.ID, &p.PrincipalType, &p.PrincipalID, &p.ResourceType, &p.ResourceID, &p.Mode); err != nil {
			return nil, fmt.Errorf("storage: scan data perm: %w", err)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SetDataPerms 整批替换某主体的授权明细。
func (s *Store) SetDataPerms(ctx context.Context, principalType string, principalID int64, perms []DataPerm) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin set data perms: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx,
		`DELETE FROM data_perms WHERE principal_type=$1 AND principal_id=$2`,
		principalType, principalID); err != nil {
		return fmt.Errorf("storage: clear data perms: %w", err)
	}
	for _, p := range perms {
		if _, err := tx.Exec(ctx, `
			INSERT INTO data_perms (principal_type, principal_id, resource_type, resource_id, mode)
			VALUES ($1, $2, $3, $4, $5) ON CONFLICT DO NOTHING
		`, principalType, principalID, p.ResourceType, p.ResourceID, p.Mode); err != nil {
			return fmt.Errorf("storage: insert data perm: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// userDeviceScope 是有效数据权限的计算结果：
// AllDevices=true 时绕过过滤；否则 AllowDevices 为可见设备 ID 白名单。
type userDeviceScope struct {
	AllDevices bool
	AllowDevices map[int64]struct{}
}

// ComputeDeviceScope 计算用户的有效设备可见集合。
// 规则（对齐 Zabbix）：
//   1. admin 角色 / scope_mode='all' → 全部
//   2. 收集 用户自身明细 + 所属用户组明细
//   3. deny 短路（任何 deny 命中即不可见）；rw > read
//   4. 组授权展开为该组设备 + 单设备授权
func (s *Store) ComputeDeviceScope(ctx context.Context, ua UserAccess, allDevices []domain.Device) (userDeviceScope, error) {
	if ua.Role == "admin" || ua.Permissions.Has("*") {
		return userDeviceScope{AllDevices: true}, nil
	}
	// 收集主体：用户自身 + 所属用户组
	type principal struct{ ptype string; pid int64 }
	principals := []principal{{"user", ua.UserID}}
	gids, err := s.ListUserGroupsOfUser(ctx, ua.UserID)
	if err != nil {
		return userDeviceScope{}, err
	}
	for _, gid := range gids {
		principals = append(principals, principal{"usergroup", gid})
	}

	// 汇总授权：deviceID → mode（deny 优先，其次 rw>read）
	rank := map[string]int{DataModeRead: 1, DataModeRW: 2, DataModeDeny: 3}
	allow := map[int64]string{} // deviceID → 最佳 mode
	deny := map[int64]bool{}

	// 设备组 → 设备展开索引（未分组设备归入虚拟组 0，可被 group_id=0 的授权行命中）
	groupDevs := map[int64][]int64{}
	for _, d := range allDevices {
		gid := int64(0)
		if d.GroupID != nil {
			gid = *d.GroupID
		}
		groupDevs[gid] = append(groupDevs[gid], d.ID)
	}

	apply := func(perms []DataPerm) {
		for _, p := range perms {
			var targets []int64
			if p.ResourceType == "device_group" {
				targets = groupDevs[p.ResourceID]
			} else {
				targets = []int64{p.ResourceID}
			}
			for _, did := range targets {
				if p.Mode == DataModeDeny {
					deny[did] = true
					continue
				}
				if deny[did] {
					continue
				}
				if rank[p.Mode] > rank[allow[did]] {
					allow[did] = p.Mode
				}
			}
		}
	}

	for _, pr := range principals {
		perms, err := s.ListDataPerms(ctx, pr.ptype, pr.pid)
		if err != nil {
			return userDeviceScope{}, err
		}
		apply(perms)
	}

	allowSet := map[int64]struct{}{}
	for did := range allow {
		if !deny[did] {
			allowSet[did] = struct{}{}
		}
	}
	return userDeviceScope{AllowDevices: allowSet}, nil
}

// FilterDevicesByScope 按有效权限过滤设备列表（admin/all 由 ComputeDeviceScope 判定）。
func FilterDevicesByScope(devices []domain.Device, scope userDeviceScope) []domain.Device {
	if scope.AllDevices {
		return devices
	}
	out := make([]domain.Device, 0, len(scope.AllowDevices))
	for _, d := range devices {
		if _, ok := scope.AllowDevices[d.ID]; ok {
			out = append(out, d)
		}
	}
	return out
}
