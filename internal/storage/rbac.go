package storage

// rbac.go：角色与用户权限上下文的持久化操作。
import (
	"context"
	"encoding/json"
	"fmt"

	"go-mon/internal/authz"
)

// Role 是一个角色记录。
type Role struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Permissions authz.Perms `json:"permissions"`
	Builtin     bool     `json:"builtin"`
}

// ListRoles 返回全部角色。
func (s *Store) ListRoles(ctx context.Context) ([]Role, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, description, permissions, builtin FROM roles ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list roles: %w", err)
	}
	defer rows.Close()
	var out []Role
	for rows.Next() {
		var r Role
		var perms []byte
		if err := rows.Scan(&r.ID, &r.Name, &r.Description, &perms, &r.Builtin); err != nil {
			return nil, fmt.Errorf("storage: scan role: %w", err)
		}
		if err := json.Unmarshal(perms, &r.Permissions); err != nil {
			r.Permissions = authz.Perms{}
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// GetRoleByID 返回单个角色。
func (s *Store) GetRoleByID(ctx context.Context, id int64) (Role, error) {
	var r Role
	var perms []byte
	err := s.pool.QueryRow(ctx,
		`SELECT id, name, description, permissions, builtin FROM roles WHERE id=$1`, id).
		Scan(&r.ID, &r.Name, &r.Description, &perms, &r.Builtin)
	if err != nil {
		return r, fmt.Errorf("storage: get role: %w", err)
	}
	if err := json.Unmarshal(perms, &r.Permissions); err != nil {
		r.Permissions = authz.Perms{}
	}
	return r, nil
}

// UserAccess 是 requireAuth 加载的用户权限上下文（users JOIN roles）。
type UserAccess struct {
	UserID      int64
	Username    string
	Disabled    bool
	Role        string
	Permissions authz.Perms
	ScopeMode   string
	ScopeGroups []int64 // NULL 组以 0 表示（未分组设备虚拟组）
}

// LoadUserAccess 加载用户的角色与数据面授权（每请求调用，用户量小无压力）。
func (s *Store) LoadUserAccess(ctx context.Context, userID int64) (UserAccess, error) {
	var ua UserAccess
	var perms []byte
	// 角色解析（对齐 Zabbix：权限主体是用户组）：取所属组角色的最高者；
	// 无组时回退 users.role_id（迁移兼容）。角色优先级：admin 最高，其余按权限点数量。
	err := s.pool.QueryRow(ctx, `
		WITH my_groups AS (
			SELECT g.role_id FROM user_group_members m
			JOIN user_groups g ON g.id = m.group_id
			WHERE m.user_id = $1 AND g.role_id IS NOT NULL
		)
		SELECT u.username, COALESCE(u.disabled, false),
		       COALESCE((
		           SELECT r.name FROM my_groups mg
		           JOIN roles r ON r.id = mg.role_id
		           ORDER BY (r.name = 'admin') DESC, jsonb_array_length(r.permissions) DESC
		           LIMIT 1
		       ), COALESCE(ur.name, 'viewer')),
		       COALESCE((
		           SELECT r.permissions FROM my_groups mg
		           JOIN roles r ON r.id = mg.role_id
		           ORDER BY (r.name = 'admin') DESC, jsonb_array_length(r.permissions) DESC
		           LIMIT 1
		       ), COALESCE(ur.permissions, (SELECT permissions FROM roles WHERE name='viewer'))),
		       COALESCE(u.scope_mode, 'all')
		FROM users u LEFT JOIN roles ur ON ur.id = u.role_id
		WHERE u.id = $1
	`, userID).Scan(&ua.Username, &ua.Disabled, &ua.Role, &perms, &ua.ScopeMode)
	ua.UserID = userID
	if err != nil {
		return ua, fmt.Errorf("storage: load user access: %w", err)
	}
	if err := json.Unmarshal(perms, &ua.Permissions); err != nil {
		ua.Permissions = authz.Perms{}
	}
	if ua.ScopeMode == "groups" {
		rows, qerr := s.pool.Query(ctx, `
			SELECT COALESCE(group_id, 0) FROM user_device_perms WHERE user_id=$1
		`, userID)
		if qerr == nil {
			defer rows.Close()
			for rows.Next() {
				var gid int64
				if scanErr := rows.Scan(&gid); scanErr == nil {
					ua.ScopeGroups = append(ua.ScopeGroups, gid)
				}
			}
		}
	}
	return ua, nil
}

// AuthzScopeGroupsIDs 数据面授权组（含 0=未分组）→ SQL 过滤辅助。
// 返回 (ids, includeUngrouped)。
func (ua UserAccess) ScopeGroupIDs() (ids []int64, includeUngrouped bool) {
	for _, g := range ua.ScopeGroups {
		if g == 0 {
			includeUngrouped = true
			continue
		}
		ids = append(ids, g)
	}
	return ids, includeUngrouped
}

// HasDataAccess 判定用户对某设备分组是否有数据权限（admin/通配由调用方先行短路）。
// groupID 为 0 表示未分组设备。批次2（数据面过滤）扩展 mode 语义（rw 覆盖 read），
// 当前 ScopeGroups 只存组 ID，读权限判定即够用。
func (ua UserAccess) HasDataAccess(groupID int64, rw bool) bool {
	if ua.ScopeMode == "all" {
		return true
	}
	for _, g := range ua.ScopeGroups {
		if g == groupID {
			return true
		}
	}
	return false
}

// CreateRole 创建自定义角色（builtin=false）。
func (s *Store) CreateRole(ctx context.Context, name, description string, perms authz.Perms) (int64, error) {
	pj, err := json.Marshal(perms)
	if err != nil {
		return 0, fmt.Errorf("storage: encode role perms: %w", err)
	}
	var id int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO roles (name, description, permissions, builtin)
		VALUES ($1, $2, $3, false) RETURNING id
	`, name, description, pj).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create role: %w", err)
	}
	return id, nil
}

// UpdateRole 更新角色权限集与描述（builtin 角色允许调权限集，名称不变）。
func (s *Store) UpdateRole(ctx context.Context, id int64, description string, perms authz.Perms) error {
	pj, err := json.Marshal(perms)
	if err != nil {
		return fmt.Errorf("storage: encode role perms: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE roles SET description=$2, permissions=$3, updated_at=now() WHERE id=$1
	`, id, description, pj)
	if err != nil {
		return fmt.Errorf("storage: update role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteRole 删除自定义角色（builtin 拒绝由 handler 判定）。
// 仍引用该角色的用户回退 viewer（ON DELETE 无动作 → 置 NULL 走默认）。
func (s *Store) DeleteRole(ctx context.Context, id int64) error {
	var builtin bool
	if err := s.pool.QueryRow(ctx, `SELECT builtin FROM roles WHERE id=$1`, id).Scan(&builtin); err != nil {
		return fmt.Errorf("storage: get role: %w", err)
	}
	if builtin {
		return fmt.Errorf("storage: builtin role cannot be deleted")
	}
	// 引用用户回退 viewer
	if _, err := s.pool.Exec(ctx, `
		UPDATE users SET role_id = (SELECT id FROM roles WHERE name='viewer') WHERE role_id=$1
	`, id); err != nil {
		return fmt.Errorf("storage: detach role users: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM roles WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CountRoleUsers 返回引用某角色的用户数（删除前提示用）。
func (s *Store) CountRoleUsers(ctx context.Context, id int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users WHERE role_id=$1`, id).Scan(&n)
	return n, fmt.Errorf("storage: count role users: %w", err)
}
