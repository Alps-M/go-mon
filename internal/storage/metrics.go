package storage

import (
	"context"
	"fmt"

	"go-mon/internal/domain"
)

// 本文件是 Prometheus /metrics 导出端点的轻量聚合查询（整改 F-9）：
// 只取计数不拉明细，避免为暴露指标而搬运设备配置（含加密密文）等敏感行。

// CountDevicesByStatus 按采集可用性状态统计设备数。
func (s *Store) CountDevicesByStatus(ctx context.Context) (map[domain.DeviceStatus]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM devices GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("storage: count devices by status: %w", err)
	}
	defer rows.Close()
	out := map[domain.DeviceStatus]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, fmt.Errorf("storage: scan device status count: %w", err)
		}
		out[domain.DeviceStatus(st)] = n
	}
	return out, rows.Err()
}

// CountActiveAlertsBySeverity 按严重级别统计活跃告警事件（pending/firing）。
// severity 取关联规则的值；规则已删除或级别为空的归入 unknown。
func (s *Store) CountActiveAlertsBySeverity(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT COALESCE(NULLIF(r.severity, ''), 'unknown') AS sev, count(*)
		FROM alert_events e LEFT JOIN alert_rules r ON r.id = e.rule_id
		WHERE e.state IN ('pending', 'firing')
		GROUP BY 1
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: count active alerts by severity: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var sev string
		var n int
		if err := rows.Scan(&sev, &n); err != nil {
			return nil, fmt.Errorf("storage: scan alert severity count: %w", err)
		}
		out[sev] = n
	}
	return out, rows.Err()
}

// CountAgentsByStatus 按 agent 连接状态统计（总数 = 各状态计数求和）。
func (s *Store) CountAgentsByStatus(ctx context.Context) (map[string]int, error) {
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM agents GROUP BY status`)
	if err != nil {
		return nil, fmt.Errorf("storage: count agents by status: %w", err)
	}
	defer rows.Close()
	out := map[string]int{}
	for rows.Next() {
		var st string
		var n int
		if err := rows.Scan(&st, &n); err != nil {
			return nil, fmt.Errorf("storage: scan agent status count: %w", err)
		}
		out[st] = n
	}
	return out, rows.Err()
}
