package storage

// report_schedule.go：报表定时发送排程（F-6）的存储层。
// devices 列存 JSONB（与 POST /api/report/send 的 devices 字段同构），
// 解析在上层 server 完成，本层透传 json.RawMessage。

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// ReportSchedule 报表定时排程。
type ReportSchedule struct {
	ID         int64           `json:"id"`
	Name       string          `json:"name"`
	WindowSec  int64           `json:"window_seconds"`
	Devices    json.RawMessage `json:"devices"` // [{device_id, series_keys[], series_meta[]}]
	ChannelIDs []int64         `json:"channel_ids"`
	Note       string          `json:"note"`
	Frequency  string          `json:"frequency"` // daily | weekly
	DayOfWeek  int             `json:"day_of_week"`
	Hour       int             `json:"hour"`
	Minute     int             `json:"minute"`
	Enabled    bool            `json:"enabled"`
	LastRunAt  *time.Time      `json:"last_run_at"`
	LastOK     *bool           `json:"last_ok"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

const reportScheduleCols = `id, name, window_seconds, devices, channel_ids, note,
	frequency, day_of_week, hour, minute, enabled, last_run_at, last_ok, created_at, updated_at`

func scanReportSchedule(rs interface{ Scan(...any) error }) (ReportSchedule, error) {
	var sc ReportSchedule
	err := rs.Scan(&sc.ID, &sc.Name, &sc.WindowSec, &sc.Devices, &sc.ChannelIDs, &sc.Note,
		&sc.Frequency, &sc.DayOfWeek, &sc.Hour, &sc.Minute, &sc.Enabled, &sc.LastRunAt, &sc.LastOK, &sc.CreatedAt, &sc.UpdatedAt)
	return sc, err
}

// ListReportSchedules 返回全部排程（按 id 升序，供调度器与列表页共用）。
func (s *Store) ListReportSchedules(ctx context.Context) ([]ReportSchedule, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+reportScheduleCols+` FROM report_schedules ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list report schedules: %w", err)
	}
	defer rows.Close()
	var out []ReportSchedule
	for rows.Next() {
		sc, err := scanReportSchedule(rows)
		if err != nil {
			return nil, fmt.Errorf("storage: scan report schedule: %w", err)
		}
		out = append(out, sc)
	}
	return out, rows.Err()
}

// GetReportSchedule 返回单个排程。
func (s *Store) GetReportSchedule(ctx context.Context, id int64) (ReportSchedule, error) {
	sc, err := scanReportSchedule(s.pool.QueryRow(ctx,
		`SELECT `+reportScheduleCols+` FROM report_schedules WHERE id=$1`, id))
	if err != nil {
		return sc, fmt.Errorf("storage: get report schedule: %w", err)
	}
	return sc, nil
}

// CreateReportSchedule 新建排程，返回带 ID 的完整记录。
func (s *Store) CreateReportSchedule(ctx context.Context, sc ReportSchedule) (ReportSchedule, error) {
	row := s.pool.QueryRow(ctx, `
		INSERT INTO report_schedules (name, window_seconds, devices, channel_ids, note, frequency, day_of_week, hour, minute, enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING `+reportScheduleCols,
		sc.Name, sc.WindowSec, sc.Devices, sc.ChannelIDs, sc.Note,
		sc.Frequency, sc.DayOfWeek, sc.Hour, sc.Minute, sc.Enabled)
	sc, err := scanReportSchedule(row)
	if err != nil {
		return sc, fmt.Errorf("storage: create report schedule: %w", err)
	}
	return sc, nil
}

// UpdateReportSchedule 全量更新排程（PUT 语义），返回更新后的记录。
func (s *Store) UpdateReportSchedule(ctx context.Context, sc ReportSchedule) (ReportSchedule, error) {
	row := s.pool.QueryRow(ctx, `
		UPDATE report_schedules SET name=$2, window_seconds=$3, devices=$4, channel_ids=$5, note=$6,
		       frequency=$7, day_of_week=$8, hour=$9, minute=$10, enabled=$11, updated_at=now()
		WHERE id=$1
		RETURNING `+reportScheduleCols,
		sc.ID, sc.Name, sc.WindowSec, sc.Devices, sc.ChannelIDs, sc.Note,
		sc.Frequency, sc.DayOfWeek, sc.Hour, sc.Minute, sc.Enabled)
	sc, err := scanReportSchedule(row)
	if err != nil {
		return sc, fmt.Errorf("storage: update report schedule: %w", err)
	}
	return sc, nil
}

// DeleteReportSchedule 删除排程。
func (s *Store) DeleteReportSchedule(ctx context.Context, id int64) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM report_schedules WHERE id=$1`, id); err != nil {
		return fmt.Errorf("storage: delete report schedule: %w", err)
	}
	return nil
}

// SetScheduleRunStarted 触发前先写 last_run_at（防发送耗时跨分钟的重入/重复触发）。
func (s *Store) SetScheduleRunStarted(ctx context.Context, id int64, at time.Time) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE report_schedules SET last_run_at=$2, updated_at=now() WHERE id=$1`, id, at); err != nil {
		return fmt.Errorf("storage: set schedule run started: %w", err)
	}
	return nil
}

// SetScheduleRunResult 发送结束后写执行结果（last_ok 供列表页展示最近一次成败）。
func (s *Store) SetScheduleRunResult(ctx context.Context, id int64, ok bool) error {
	if _, err := s.pool.Exec(ctx,
		`UPDATE report_schedules SET last_ok=$2, updated_at=now() WHERE id=$1`, id, ok); err != nil {
		return fmt.Errorf("storage: set schedule run result: %w", err)
	}
	return nil
}
