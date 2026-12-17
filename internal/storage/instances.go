package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// UpsertInstances 将一轮发现（已按过滤器筛选）的实例集合物化为权威状态：
// 存在则刷新 labels 与 last_seen，不存在则插入；本轮未出现的实例删除——
// 覆盖「被过滤器排除」与「设备上已消失」两种情况（对齐 Zabbix LLD 丢失资源清理语义）。
// 只删实例行，已写入的时序历史不动（由保留策略统一清理）。
func (s *Store) UpsertInstances(ctx context.Context, set proto.InstanceSet) error {
	b := &pgx.Batch{}
	for _, inst := range set.Instances {
		// 清洗设备侧原始字符串（OctetString 二进制的发现列可能含 NUL/非法
		// UTF-8），否则 jsonb 22P05 会拖垮整批实例与同设备样本入库。
		for k, v := range inst.Labels {
			inst.Labels[k] = sanitizePgString(v)
		}
		labels, err := json.Marshal(inst.Labels)
		if err != nil {
			return fmt.Errorf("storage: encode instance labels: %w", err)
		}
		b.Queue(`
			INSERT INTO instances (device_id, group_name, key, labels, last_seen)
			VALUES ($1, $2, $3, $4, now())
			ON CONFLICT (device_id, group_name, key) DO UPDATE
			SET labels = EXCLUDED.labels, last_seen = now()
		`, set.DeviceID, set.Group, sanitizePgString(inst.Key), labels)
	}
	if len(set.Instances) > 0 {
		keys := make([]string, 0, len(set.Instances))
		for _, inst := range set.Instances {
			keys = append(keys, sanitizePgString(inst.Key))
		}
		b.Queue(`
			DELETE FROM instances
			WHERE device_id = $1 AND group_name = $2 AND NOT (key = ANY($3))
		`, set.DeviceID, set.Group, keys)
		// 同步清理已删实例的最新值缓存（current_value）：被过滤/消失的实例
		// 不再有新样本，若不清理会残留在接口总览等按最新值聚合的视图中。
		// series key 形如 d{id}/{group}/{symbol}/{instance}，按段精确匹配。
		b.Queue(`
			DELETE FROM current_value
			WHERE device_id = $1 AND split_part(series_key, '/', 2) = $2
			  AND NOT (split_part(series_key, '/', 4) = ANY($3))
		`, set.DeviceID, set.Group, keys)
	} else {
		// 本轮发现为空（全部被过滤或设备无实例）：清空该组实例与最新值
		b.Queue(`DELETE FROM instances WHERE device_id = $1 AND group_name = $2`, set.DeviceID, set.Group)
		b.Queue(`DELETE FROM current_value WHERE device_id = $1 AND split_part(series_key, '/', 2) = $2`, set.DeviceID, set.Group)
	}
	if err := s.pool.SendBatch(ctx, b).Close(); err != nil {
		// 批量失败降级逐条重放：一条坏实例不再拖垮整批发现（与 current values 同策略）。
		slog.Warn("storage: batch upsert instances failed, fallback per-row",
			"device", set.DeviceID, "group", set.Group, "rows", len(set.Instances), "err", err)
		for i, inst := range set.Instances {
			for k, v := range inst.Labels {
				inst.Labels[k] = sanitizePgString(v)
			}
			lb, err := json.Marshal(inst.Labels)
			if err != nil {
				lb = []byte(`{}`)
			}
			if _, err := s.pool.Exec(ctx, `
				INSERT INTO instances (device_id, group_name, key, labels, last_seen)
				VALUES ($1, $2, $3, $4, now())
				ON CONFLICT (device_id, group_name, key) DO UPDATE
				SET labels = EXCLUDED.labels, last_seen = now()
			`, set.DeviceID, set.Group, sanitizePgString(inst.Key), lb); err != nil {
				slog.Warn("storage: skip bad instance row",
					"device", set.DeviceID, "group", set.Group, "row", i, "key", inst.Key, "err", err)
			}
		}
		return nil
	}
	return nil
}

// ListInstances 返回设备的全部监控实例，按组与键排序。
func (s *Store) ListInstances(ctx context.Context, deviceID int64) ([]domain.Instance, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, device_id, group_name, key, labels, discovered_at, last_seen
		FROM instances WHERE device_id = $1
		ORDER BY group_name, key
	`, deviceID)
	if err != nil {
		return nil, fmt.Errorf("storage: list instances: %w", err)
	}
	defer rows.Close()

	var out []domain.Instance
	for rows.Next() {
		var inst domain.Instance
		var labels []byte
		if err := rows.Scan(&inst.ID, &inst.DeviceID, &inst.Group, &inst.Key,
			&labels, &inst.DiscoveredAt, &inst.LastSeen); err != nil {
			return nil, fmt.Errorf("storage: scan instance: %w", err)
		}
		if err := json.Unmarshal(labels, &inst.Labels); err != nil {
			return nil, fmt.Errorf("storage: decode instance labels: %w", err)
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}

// ListInstancesByGroup 返回设备指定组的实例快照（表格卡等按组消费的场景）。
func (s *Store) ListInstancesByGroup(ctx context.Context, deviceID int64, group string) ([]domain.Instance, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, device_id, group_name, key, labels, discovered_at, last_seen
		FROM instances WHERE device_id = $1 AND group_name = $2
		ORDER BY key
	`, deviceID, group)
	if err != nil {
		return nil, fmt.Errorf("storage: list instances by group: %w", err)
	}
	defer rows.Close()

	var out []domain.Instance
	for rows.Next() {
		var inst domain.Instance
		var labels []byte
		if err := rows.Scan(&inst.ID, &inst.DeviceID, &inst.Group, &inst.Key,
			&labels, &inst.DiscoveredAt, &inst.LastSeen); err != nil {
			return nil, fmt.Errorf("storage: scan instance: %w", err)
		}
		if err := json.Unmarshal(labels, &inst.Labels); err != nil {
			return nil, fmt.Errorf("storage: decode instance labels: %w", err)
		}
		out = append(out, inst)
	}
	return out, rows.Err()
}
