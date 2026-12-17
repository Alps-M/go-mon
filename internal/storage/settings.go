package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// SettingLLDPPolling 是全局 LLDP 邻居采集开关的 settings 键：
// 值 "false" = 关闭（缺省/解析失败均视为开启）。
const SettingLLDPPolling = "lldp_polling_enabled"

// LLDPPollingEnabled 读取全局 LLDP 采集开关（键不存在 = 开启）。
// 与设备级 devices.lldp_enabled 两级联动：生效 = 全局开 && 设备开。
func (s *Store) LLDPPollingEnabled(ctx context.Context) bool {
	v, err := s.GetSetting(ctx, SettingLLDPPolling)
	return err != nil || v != "false"
}

// GetSetting 读取键值；不存在返回 ErrNotFound。
func (s *Store) GetSetting(ctx context.Context, key string) (string, error) {
	var value string
	err := s.pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", fmt.Errorf("storage: get setting %q: %w", key, err)
	}
	return value, nil
}

// SetSetting 写入键值（upsert）。
func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO settings (key, value) VALUES ($1, $2)
		ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value
	`, key, value)
	if err != nil {
		return fmt.Errorf("storage: set setting %q: %w", key, err)
	}
	return nil
}

// DeleteSetting 删除键值；键不存在视为成功。
func (s *Store) DeleteSetting(ctx context.Context, key string) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM settings WHERE key = $1`, key)
	if err != nil {
		return fmt.Errorf("storage: delete setting %q: %w", key, err)
	}
	return nil
}
