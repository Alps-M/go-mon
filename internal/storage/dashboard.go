package storage

import (
	"context"
	"fmt"
	"time"

	"go-mon/internal/domain"
)

// GetDashboardStats 返回总览页统计快照：设备/agent/告警计数、按严重度分布、最近告警（带名称）。
func (s *Store) GetDashboardStats(ctx context.Context) (domain.DashboardStats, error) {
	var out domain.DashboardStats
	out.AlertBySeverity = map[string]int64{}

	// 设备按状态计数。
	rows, err := s.pool.Query(ctx, `SELECT status, count(*) FROM devices GROUP BY status`)
	if err != nil {
		return out, fmt.Errorf("storage: dashboard devices by status: %w", err)
	}
	for rows.Next() {
		var st string
		var n int64
		if err := rows.Scan(&st, &n); err != nil {
			rows.Close()
			return out, fmt.Errorf("storage: scan dashboard device status: %w", err)
		}
		out.DeviceTotal += n
		switch domain.DeviceStatus(st) {
		case domain.DeviceAvailable:
			out.DeviceAvailable = n
		case domain.DeviceUnreachable:
			out.DeviceUnreachable = n
		default:
			out.DeviceUnknown += n
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: iterate dashboard device status: %w", err)
	}

	// agent 总数与在线数。
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*), count(*) FILTER (WHERE status = 'online') FROM agents`,
	).Scan(&out.AgentTotal, &out.AgentOnline); err != nil {
		return out, fmt.Errorf("storage: dashboard agents: %w", err)
	}

	// 活跃告警（pending/firing）计数与按严重度分布。
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM alert_events WHERE state IN ('pending', 'firing')`,
	).Scan(&out.AlertPending); err != nil {
		return out, fmt.Errorf("storage: dashboard alert pending: %w", err)
	}
	rows, err = s.pool.Query(ctx, `
		SELECT COALESCE(r.severity, ''), count(*)
		FROM alert_events e LEFT JOIN alert_rules r ON r.id = e.rule_id
		WHERE e.state IN ('pending', 'firing')
		GROUP BY r.severity
	`)
	if err != nil {
		return out, fmt.Errorf("storage: dashboard alerts by severity: %w", err)
	}
	for rows.Next() {
		var sev string
		var n int64
		if err := rows.Scan(&sev, &n); err != nil {
			rows.Close()
			return out, fmt.Errorf("storage: scan dashboard severity: %w", err)
		}
		out.AlertBySeverity[sev] = n
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return out, fmt.Errorf("storage: iterate dashboard severity: %w", err)
	}

	// 最近活跃告警（带规则/设备名），总览页列表用。
	rows, err = s.pool.Query(ctx, `
		SELECT e.id, e.rule_id, e.device_id, e.series_key, e.state, e.value, e.started_at, e.resolved_at,
		       e.last_notified_at, e.notify_count, e.ack_by, e.ack_at, e.ack_note,
		       COALESCE(r.name, ''), COALESCE(d.name, '')
		FROM alert_events e
		LEFT JOIN alert_rules r ON r.id = e.rule_id
		LEFT JOIN devices d ON d.id = e.device_id
		WHERE e.state IN ('pending', 'firing')
		ORDER BY e.started_at DESC LIMIT 8
	`)
	if err != nil {
		return out, fmt.Errorf("storage: dashboard recent events: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var ev domain.AlertEventNamed
		if err := rows.Scan(&ev.ID, &ev.RuleID, &ev.DeviceID, &ev.SeriesKey, &ev.State,
			&ev.Value, &ev.StartedAt, &ev.ResolvedAt, &ev.LastNotifiedAt, &ev.NotifyCount,
			&ev.AckBy, &ev.AckAt, &ev.AckNote,
			&ev.RuleName, &ev.DeviceName); err != nil {
			return out, fmt.Errorf("storage: scan dashboard recent event: %w", err)
		}
		out.RecentEvents = append(out.RecentEvents, ev)
	}
	return out, rows.Err()
}

// AvailabilityStats 计算每台设备在 [from, to] 窗口内的可用时长占比。
// 算法：起点取 max(from, 设备创建时间)；窗口前最后一条状态历史作为初始状态
// （无历史视为 available，与设备"默认可达"语义一致），窗口内状态变化折叠成区间，
// 尾段延续到最后已知状态并截止于 min(to, now)。
func (s *Store) AvailabilityStats(ctx context.Context, from, to time.Time) ([]domain.AvailabilityStat, error) {
	// 全部设备：id/name/host/当前状态/创建时间。
	type devInfo struct {
		id        int64
		name      string
		host      string
		current   domain.DeviceStatus
		createdAt time.Time
	}
	rows, err := s.pool.Query(ctx, `SELECT id, name, host, status, created_at FROM devices ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: availability devices: %w", err)
	}
	devs := map[int64]*devInfo{}
	var order []int64
	for rows.Next() {
		d := &devInfo{}
		if err := rows.Scan(&d.id, &d.name, &d.host, &d.current, &d.createdAt); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan availability device: %w", err)
		}
		devs[d.id] = d
		order = append(order, d.id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate availability devices: %w", err)
	}

	// 窗口前最后状态（初始状态）。
	rows, err = s.pool.Query(ctx, `
		SELECT DISTINCT ON (device_id) device_id, status
		FROM device_status_history WHERE at < $1
		ORDER BY device_id, at DESC
	`, from)
	if err != nil {
		return nil, fmt.Errorf("storage: availability initial status: %w", err)
	}
	initStatus := map[int64]domain.DeviceStatus{}
	for rows.Next() {
		var id int64
		var st domain.DeviceStatus
		if err := rows.Scan(&id, &st); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan availability initial status: %w", err)
		}
		initStatus[id] = st
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate availability initial status: %w", err)
	}

	// 窗口内状态变化事件（按设备分组）。
	rows, err = s.pool.Query(ctx, `
		SELECT device_id, at, status FROM device_status_history
		WHERE at >= $1 AND at < $2
		ORDER BY device_id, at
	`, from, to)
	if err != nil {
		return nil, fmt.Errorf("storage: availability events: %w", err)
	}
	type ev struct {
		at     time.Time
		status domain.DeviceStatus
	}
	evs := map[int64][]ev{}
	for rows.Next() {
		var id int64
		var e ev
		if err := rows.Scan(&id, &e.at, &e.status); err != nil {
			rows.Close()
			return nil, fmt.Errorf("storage: scan availability event: %w", err)
		}
		evs[id] = append(evs[id], e)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: iterate availability events: %w", err)
	}

	// 折叠区间计算 up 时长。
	now := time.Now()
	end := to
	if now.Before(end) {
		end = now
	}
	out := make([]domain.AvailabilityStat, 0, len(order))
	for _, id := range order {
		d := devs[id]
		start := from
		if d.createdAt.After(start) {
			start = d.createdAt
		}
		if !start.Before(end) { // 窗口内未存活，跳过
			continue
		}
		cur := domain.DeviceAvailable // 无历史默认可用
		if st, ok := initStatus[id]; ok {
			cur = st
		}
		var upSec, totalSec float64
		last := start
		add := func(t time.Time) {
			dur := t.Sub(last).Seconds()
			if dur > 0 {
				totalSec += dur
				if cur == domain.DeviceAvailable {
					upSec += dur
				}
			}
		}
		for _, e := range evs[id] {
			if e.at.After(end) {
				break
			}
			add(e.at)
			cur = e.status
			last = e.at
		}
		add(end)

		ratio := 0.0
		if totalSec > 0 {
			ratio = upSec / totalSec
		}
		out = append(out, domain.AvailabilityStat{
			DeviceID:   d.id,
			DeviceName: d.name,
			Host:       d.host,
			UpSec:      upSec,
			TotalSec:   totalSec,
			UpRatio:    float64(int(ratio*10000)) / 10000, // 保留四位（前端展示两位）
			Current:    d.current,
		})
	}
	return out, nil
}
