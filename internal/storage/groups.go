package storage

import (
	"context"
	"errors"
	"fmt"

	"go-mon/internal/domain"
)

// ListDeviceGroups 返回全部分组。
func (s *Store) ListDeviceGroups(ctx context.Context) ([]domain.DeviceGroup, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name FROM device_groups ORDER BY id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list device groups: %w", err)
	}
	defer rows.Close()

	var out []domain.DeviceGroup
	for rows.Next() {
		var g domain.DeviceGroup
		if err := rows.Scan(&g.ID, &g.Name); err != nil {
			return nil, fmt.Errorf("storage: scan device group: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// CreateDeviceGroup 创建分组（重名拒绝，唯一约束兜底）。
func (s *Store) CreateDeviceGroup(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO device_groups (name) VALUES ($1) RETURNING id
	`, name).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create device group: %w", err)
	}
	return id, nil
}

// DeleteDeviceGroup 删除分组；组内仍有设备时返回错误（不级联）。
func (s *Store) DeleteDeviceGroup(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM device_groups g
		WHERE g.id = $1 AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.group_id = g.id)
	`, id)
	if err != nil {
		return fmt.Errorf("storage: delete device group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("storage: group not found or still has devices")
	}
	return nil
}

// UpdateDeviceGroup 重命名分组（重名拒绝，唯一约束兜底）。
func (s *Store) UpdateDeviceGroup(ctx context.Context, id int64, name string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE device_groups SET name = $2 WHERE id = $1
	`, id, name)
	if err != nil {
		return fmt.Errorf("storage: update device group: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return errors.New("storage: group not found")
	}
	return nil
}

// CountDevicesInGroup 返回分组中的设备数（删除前校验用）。
func (s *Store) CountDevicesInGroup(ctx context.Context, id int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `SELECT count(*) FROM devices WHERE group_id = $1`, id).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("storage: count devices in group: %w", err)
	}
	return n, nil
}
