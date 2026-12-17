package storage

// collection_issues.go：采集异常登记（指标持续静默）的持久化操作。
// runner 每轮成功采集后按组全量上报该组静默指标，hub 同步登记供前端统一警示。
import (
	"context"
	"fmt"
	"time"
)

// CollectionIssueInput 是 runner 上报的单条采集异常（同步登记用）。
type CollectionIssueInput struct {
	Symbol string
	Reason string
	Since  time.Time
}

// CollectionIssue 是一条登记在案的采集异常（含设备名，供前端展示）。
type CollectionIssue struct {
	DeviceID   int64     `json:"device_id"`
	DeviceName string    `json:"device_name"`
	Group      string    `json:"group_name"`
	Symbol     string    `json:"symbol"`
	Reason     string    `json:"reason"`
	Since      time.Time `json:"since"`
	LastSeen   time.Time `json:"last_seen"`
}

// SyncCollectionIssues 以组为单位替换采集异常登记：issues 为空表示该组全部
// 恢复，删除该组全部登记。同时清理 15 分钟未刷新的陈旧登记（组被移除、
// 设备停采后自愈）。仅分组上报路径（RealtimeUpdate.Group 非空）调用。
func (s *Store) SyncCollectionIssues(ctx context.Context, deviceID int64, group string, issues []CollectionIssueInput) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: sync collection issues begin: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM collection_issues WHERE device_id = $1 AND group_name = $2`, deviceID, group); err != nil {
		return fmt.Errorf("storage: sync collection issues clear: %w", err)
	}
	for _, iss := range issues {
		if _, err := tx.Exec(ctx, `
			INSERT INTO collection_issues (device_id, group_name, symbol, reason, since_ts, last_seen)
			VALUES ($1, $2, $3, $4, $5, now())
			ON CONFLICT (device_id, group_name, symbol) DO UPDATE
			SET reason = EXCLUDED.reason, since_ts = EXCLUDED.since_ts, last_seen = now()
		`, deviceID, group, iss.Symbol, iss.Reason, iss.Since); err != nil {
			return fmt.Errorf("storage: sync collection issues upsert: %w", err)
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM collection_issues
		WHERE device_id = $1 AND last_seen < now() - interval '15 minutes'
	`, deviceID); err != nil {
		return fmt.Errorf("storage: sync collection issues stale purge: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: sync collection issues commit: %w", err)
	}
	return nil
}

// ListCollectionIssues 返回全部采集异常登记（含设备名）。
func (s *Store) ListCollectionIssues(ctx context.Context) ([]CollectionIssue, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT ci.device_id, d.name, ci.group_name, ci.symbol, ci.reason, ci.since_ts, ci.last_seen
		FROM collection_issues ci
		JOIN devices d ON d.id = ci.device_id
		ORDER BY ci.device_id, ci.group_name, ci.symbol
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list collection issues: %w", err)
	}
	defer rows.Close()
	out := []CollectionIssue{}
	for rows.Next() {
		var iss CollectionIssue
		if err := rows.Scan(&iss.DeviceID, &iss.DeviceName, &iss.Group, &iss.Symbol, &iss.Reason, &iss.Since, &iss.LastSeen); err != nil {
			return nil, fmt.Errorf("storage: scan collection issue: %w", err)
		}
		out = append(out, iss)
	}
	return out, rows.Err()
}
