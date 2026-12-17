package storage

// users_rbac.go：用户管理（users:manage）的持久化操作。
// 防锁死约束在 handler 层实现；本层提供原子计数与安全删除。
import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// ManagedUser 是用户管理的完整视图（含角色、所属用户组与状态）。
type ManagedUser struct {
	ID          int64     `json:"id"`
	Username    string    `json:"username"`
	RoleID      *int64    `json:"role_id"`
	Role        string    `json:"role"`
	Disabled    bool      `json:"disabled"`
	ScopeMode   string    `json:"scope_mode"`
	Groups      []GroupRef `json:"groups"` // 所属用户组（Zabbix：用户经组承载数据权限）
	CreatedAt   time.Time `json:"created_at"`
	HasPassword bool      `json:"-"`
}

// GroupRef 是所属用户组的引用。
type GroupRef struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ListManagedUsers 返回全部用户（含角色）。
func (s *Store) ListManagedUsers(ctx context.Context) ([]ManagedUser, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT u.id, u.username, u.role_id, COALESCE(r.name, 'viewer'),
		       COALESCE(u.disabled, false), COALESCE(u.scope_mode, 'all'), u.created_at,
		       COALESCE((
		           SELECT json_agg(json_build_object('id', g.id, 'name', g.name) ORDER BY g.name)
		           FROM user_group_members m JOIN user_groups g ON g.id = m.group_id
		           WHERE m.user_id = u.id
		       ), '[]'::json)
		FROM users u LEFT JOIN roles r ON r.id = u.role_id
		ORDER BY u.id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list managed users: %w", err)
	}
	defer rows.Close()
	var out []ManagedUser
	for rows.Next() {
		var u ManagedUser
		var groups []byte
		if err := rows.Scan(&u.ID, &u.Username, &u.RoleID, &u.Role, &u.Disabled, &u.ScopeMode, &u.CreatedAt, &groups); err != nil {
			return nil, fmt.Errorf("storage: scan managed user: %w", err)
		}
		if err := json.Unmarshal(groups, &u.Groups); err != nil {
			u.Groups = []GroupRef{}
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

// CountAdmins 返回可用的 admin 角色用户数（防锁死校验用）。
func (s *Store) CountAdmins(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM users u JOIN roles r ON r.id = u.role_id
		WHERE r.name = 'admin' AND COALESCE(u.disabled, false) = false
	`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count admins: %w", err)
	}
	return n, nil
}

// IsLastAdmin 判定该用户是否为最后一个可用 admin。
func (s *Store) IsLastAdmin(ctx context.Context, userID int64) (bool, error) {
	var n int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM users u JOIN roles r ON r.id = u.role_id
		WHERE r.name = 'admin' AND COALESCE(u.disabled, false) = false AND u.id <> $1
	`, userID).Scan(&n)
	if err != nil {
		return false, fmt.Errorf("storage: check last admin: %w", err)
	}
	return n == 0, nil
}

// UpdateUserAdmin 用户管理的更新：角色/禁用/scope_mode/密码/所属用户组（可空字段跳过）。
// GroupIDs 非 nil 时整批替换该用户的组成员关系（Zabbix：用户表单里选所属组）。
func (s *Store) UpdateUserAdmin(ctx context.Context, userID int64, roleID *int64, disabled *bool, scopeMode *string, passwordHash *string, groupIDs *[]int64) error {
	if groupIDs != nil {
		if err := s.ReplaceUserGroupMemberships(ctx, userID, *groupIDs); err != nil {
			return err
		}
	}
	sets := []string{}
	args := []any{userID}
	i := 2
	if roleID != nil {
		sets = append(sets, fmt.Sprintf("role_id=$%d", i))
		args = append(args, *roleID)
		i++
	}
	if disabled != nil {
		sets = append(sets, fmt.Sprintf("disabled=$%d", i))
		args = append(args, *disabled)
		i++
	}
	if scopeMode != nil {
		sets = append(sets, fmt.Sprintf("scope_mode=$%d", i))
		args = append(args, *scopeMode)
		i++
	}
	if passwordHash != nil {
		sets = append(sets, fmt.Sprintf("password_hash=$%d", i))
		args = append(args, *passwordHash)
		i++
	}
	if len(sets) == 0 {
		return nil
	}
	// 任一管理属性（角色/禁用/scope/密码）变更都自增会话代数：
	// 已签发会话的签名绑定旧 epoch，服务端比对不一致立即全部失效（整改 E-1）。
	sets = append(sets, "session_epoch=session_epoch+1")
	tag, err := s.pool.Exec(ctx, `UPDATE users SET `+joinSets(sets)+` WHERE id=$1`, args...)
	if err != nil {
		return fmt.Errorf("storage: update user admin: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteUserByID 删除用户。
func (s *Store) DeleteUserByID(ctx context.Context, userID int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM users WHERE id=$1`, userID)
	if err != nil {
		return fmt.Errorf("storage: delete user: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GetUserSessionEpoch 返回用户当前会话代数（会话签名绑定该值，校验时比对）。
// 用户不存在返回 ErrNotFound——validate 据此拒绝已删除用户的存量 token。
func (s *Store) GetUserSessionEpoch(ctx context.Context, userID int64) (int64, error) {
	var epoch int64
	err := s.pool.QueryRow(ctx, `SELECT session_epoch FROM users WHERE id=$1`, userID).Scan(&epoch)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNotFound
	}
	if err != nil {
		return 0, fmt.Errorf("storage: get session epoch: %w", err)
	}
	return epoch, nil
}

// CreateManagedUser 创建用户（含角色与 scope；两者均为冗余展示，有效值由所属组解析）。
// roleID<=0 时存 NULL（角色由组决定，无外键冲突）。
func (s *Store) CreateManagedUser(ctx context.Context, username, passwordHash string, roleID int64, scopeMode string) (int64, error) {
	if scopeMode == "" {
		scopeMode = "all"
	}
	var rolePtr *int64
	if roleID > 0 {
		rolePtr = &roleID
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO users (username, password_hash, role_id, scope_mode)
		VALUES ($1, $2, $3, $4) RETURNING id
	`, username, passwordHash, rolePtr, scopeMode).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create managed user: %w", err)
	}
	return id, nil
}

func joinSets(sets []string) string {
	out := ""
	for i, s := range sets {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}


// ReplaceUserGroupMemberships 整批替换用户所属的用户组（用户表单"所属用户组"保存）。
func (s *Store) ReplaceUserGroupMemberships(ctx context.Context, userID int64, groupIDs []int64) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: begin memberships: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM user_group_members WHERE user_id=$1`, userID); err != nil {
		return fmt.Errorf("storage: clear memberships: %w", err)
	}
	for _, gid := range groupIDs {
		if _, err := tx.Exec(ctx,
			`INSERT INTO user_group_members (group_id, user_id) VALUES ($1, $2) ON CONFLICT DO NOTHING`,
			gid, userID); err != nil {
			return fmt.Errorf("storage: insert membership %d: %w", gid, err)
		}
	}
	return tx.Commit(ctx)
}
