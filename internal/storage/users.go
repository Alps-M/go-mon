package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// User 是登录账号的最小表示。
type User struct {
	ID           int64
	Username     string
	PasswordHash string
	Disabled     bool
}

// CountUsers 返回用户总数（首启引导 admin 用）。
func (s *Store) CountUsers(ctx context.Context) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM users`).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count users: %w", err)
	}
	return n, nil
}

// CreateUser 插入用户（密码需已 bcrypt 哈希），默认绑定内置 admin 角色。
// 全新部署时 0036 迁移的存量角色回填发生在 users 为空之前，首建账号若不
// 显式绑角色会得到 NULL 权限（登录后 403 missing permission devices:read）。
func (s *Store) CreateUser(ctx context.Context, username, passwordHash string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO users (username, password_hash, role_id)
		VALUES ($1, $2, (SELECT id FROM roles WHERE name='admin'))
		RETURNING id
	`, username, passwordHash).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create user: %w", err)
	}
	return id, nil
}

// RepairUserRoles 启动自愈：为无角色的用户补绑内置角色（幂等）——
// 最早的账号视为管理员，其余回退 viewer（与 0036 存量迁移语义一致）。
// 覆盖旧版本首启创建的 admin（role_id NULL）在容器全新部署后的修复。
func (s *Store) RepairUserRoles(ctx context.Context) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE users SET role_id = (SELECT id FROM roles WHERE name='admin')
		WHERE role_id IS NULL
		  AND id = (SELECT min(id) FROM users WHERE role_id IS NULL)
	`); err != nil {
		return fmt.Errorf("storage: repair user roles admin: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE users SET role_id = (SELECT id FROM roles WHERE name='viewer')
		WHERE role_id IS NULL
	`); err != nil {
		return fmt.Errorf("storage: repair user roles viewer: %w", err)
	}
	return nil
}

// GetUserByUsername 按用户名取用户；不存在返回 ErrNotFound。
func (s *Store) GetUserByUsername(ctx context.Context, username string) (User, error) {
	var u User
	err := s.pool.QueryRow(ctx, `
		SELECT id, username, password_hash, COALESCE(disabled, false) FROM users WHERE username = $1
	`, username).Scan(&u.ID, &u.Username, &u.PasswordHash, &u.Disabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNotFound
	}
	if err != nil {
		return User{}, fmt.Errorf("storage: get user: %w", err)
	}
	return u, nil
}
