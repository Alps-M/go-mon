package storage

// logging.go：操作日志与 agent 事件日志的写入与查询。
import (
	"context"
	"fmt"
	"log/slog"
	"time"
)

// OperationLog 是一条用户操作日志。
type OperationLog struct {
	ID         int64     `json:"id"`
	Username   string    `json:"username"`
	Action     string    `json:"action"`
	Resource   string    `json:"resource"`
	ResourceID string    `json:"resource_id"`
	Detail     string    `json:"detail"`
	IP         string    `json:"ip"`
	CreatedAt  time.Time `json:"created_at"`
}

// AgentLog 是一条 agent 事件日志。
type AgentLog struct {
	ID        int64     `json:"id"`
	AgentID   int64     `json:"agent_id"`
	AgentName string    `json:"agent_name"`
	Event     string    `json:"event"`
	Detail    string    `json:"detail"`
	CreatedAt time.Time `json:"created_at"`
}

// LogOperation 写入一条操作日志（失败不阻断业务，但记 WARN 便于发现写库异常）。
func (s *Store) LogOperation(ctx context.Context, username, action, resource, resourceID, detail, ip string) {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO operation_logs (username, action, resource, resource_id, detail, ip)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, username, action, resource, resourceID, detail, ip)
	if err != nil {
		slog.Warn("storage: log operation failed", "err", err)
	}
}

// LogAgentEvent 写入一条 agent 事件日志（失败不阻断业务，但记 WARN 便于发现写库异常）。
func (s *Store) LogAgentEvent(ctx context.Context, agentID int64, agentName, event, detail string) {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO agent_logs (agent_id, agent_name, event, detail)
		VALUES ($1, $2, $3, $4)
	`, agentID, agentName, event, detail)
	if err != nil {
		slog.Warn("storage: log agent event failed", "err", err)
	}
}

// QueryOperationLogs 查询操作日志（支持过滤）。
func (s *Store) QueryOperationLogs(ctx context.Context, action, search string, since time.Time, limit int) ([]OperationLog, error) {
	query := `SELECT id, username, action, resource, resource_id, detail, ip, created_at FROM operation_logs WHERE 1=1`
	args := []any{}
	if action != "" {
		args = append(args, action)
		query += fmt.Sprintf(` AND action = $%d`, len(args))
	}
	if search != "" {
		args = append(args, "%"+search+"%")
		query += fmt.Sprintf(` AND (username ILIKE $%d OR detail ILIKE $%d OR resource ILIKE $%d)`, len(args), len(args), len(args))
	}
	if !since.IsZero() {
		args = append(args, since)
		query += fmt.Sprintf(` AND created_at >= $%d`, len(args))
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT %d`, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: query operation logs: %w", err)
	}
	defer rows.Close()

	var out []OperationLog
	for rows.Next() {
		var l OperationLog
		if err := rows.Scan(&l.ID, &l.Username, &l.Action, &l.Resource, &l.ResourceID, &l.Detail, &l.IP, &l.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan operation log: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// QueryAgentLogs 查询 agent 事件日志。
func (s *Store) QueryAgentLogs(ctx context.Context, event, search string, since time.Time, limit int) ([]AgentLog, error) {
	query := `SELECT id, agent_id, agent_name, event, detail, created_at FROM agent_logs WHERE 1=1`
	args := []any{}
	if event != "" {
		args = append(args, event)
		query += fmt.Sprintf(` AND event = $%d`, len(args))
	}
	if search != "" {
		args = append(args, "%"+search+"%")
		query += fmt.Sprintf(` AND (agent_name ILIKE $%d OR detail ILIKE $%d)`, len(args), len(args))
	}
	if !since.IsZero() {
		args = append(args, since)
		query += fmt.Sprintf(` AND created_at >= $%d`, len(args))
	}
	query += fmt.Sprintf(` ORDER BY created_at DESC LIMIT %d`, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: query agent logs: %w", err)
	}
	defer rows.Close()

	var out []AgentLog
	for rows.Next() {
		var l AgentLog
		if err := rows.Scan(&l.ID, &l.AgentID, &l.AgentName, &l.Event, &l.Detail, &l.CreatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan agent log: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// PurgeOldLogs 清理超过保留期的日志（默认 90 天）。
func (s *Store) PurgeOldLogs(ctx context.Context, keepDays int) error {
	cutoff := time.Now().AddDate(0, 0, -keepDays)
	for _, table := range []string{"operation_logs", "agent_logs"} {
		if _, err := s.pool.Exec(ctx, fmt.Sprintf(`DELETE FROM %s WHERE created_at < $1`, table), cutoff); err != nil {
			return fmt.Errorf("storage: purge %s: %w", table, err)
		}
	}
	return nil
}

// NotificationLog 是一条通知发送日志（告警渠道发送或报表发送）。
type NotificationLog struct {
	ID          int64     `json:"id"`
	Source      string    `json:"source"` // alert | report
	ChannelID   *int64    `json:"channel_id"`
	ChannelName string    `json:"channel_name"`
	ChannelType string    `json:"channel_type"`
	RuleName    string    `json:"rule_name"`
	DeviceID    *int64    `json:"device_id"`
	DeviceName  string    `json:"device_name"`
	SeriesKey   string    `json:"series_key"`
	State       string    `json:"state"`
	OK          bool      `json:"ok"`
	Error       string    `json:"error"`
	SentAt      time.Time `json:"sent_at"`
	MsgTitle    string    `json:"msg_title"` // 渲染后的发送内容（日志页点开查看）
	MsgBody     string    `json:"msg_body"`
}

// InsertNotificationLog 记录一条通知发送日志。
func (s *Store) InsertNotificationLog(ctx context.Context, l NotificationLog) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO notification_logs (source, channel_id, channel_name, channel_type, rule_name, device_id, device_name, series_key, state, ok, error, msg_title, msg_body)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
	`, l.Source, l.ChannelID, l.ChannelName, l.ChannelType, l.RuleName, l.DeviceID, l.DeviceName, l.SeriesKey, l.State, l.OK, l.Error, l.MsgTitle, l.MsgBody)
	if err != nil {
		return fmt.Errorf("storage: insert notification log: %w", err)
	}
	return nil
}

// ListNotificationLogs 返回通知日志（按时间倒序，支持 source/ok/since 过滤，最多 limit 条）。
func (s *Store) ListNotificationLogs(ctx context.Context, source string, ok *bool, since time.Time, limit int) ([]NotificationLog, error) {
	if limit <= 0 || limit > 1000 {
		limit = 200
	}
	query := `SELECT id, source, channel_id, channel_name, channel_type, rule_name, device_id, device_name, series_key, state, ok, error, sent_at, msg_title, msg_body FROM notification_logs WHERE 1=1`
	args := []any{}
	if source != "" {
		args = append(args, source)
		query += fmt.Sprintf(` AND source = $%d`, len(args))
	}
	if ok != nil {
		args = append(args, *ok)
		query += fmt.Sprintf(` AND ok = $%d`, len(args))
	}
	if !since.IsZero() {
		args = append(args, since)
		query += fmt.Sprintf(` AND sent_at >= $%d`, len(args))
	}
	query += fmt.Sprintf(` ORDER BY sent_at DESC LIMIT %d`, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("storage: list notification logs: %w", err)
	}
	defer rows.Close()
	var out []NotificationLog
	for rows.Next() {
		var l NotificationLog
		if err := rows.Scan(&l.ID, &l.Source, &l.ChannelID, &l.ChannelName, &l.ChannelType, &l.RuleName, &l.DeviceID, &l.DeviceName, &l.SeriesKey, &l.State, &l.OK, &l.Error, &l.SentAt, &l.MsgTitle, &l.MsgBody); err != nil {
			return nil, fmt.Errorf("storage: scan notification log: %w", err)
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
