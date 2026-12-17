package server

// report_schedule.go：报表定时发送（F-6）。
// 调度器为进程内后台任务（与告警引擎/housekeeper 同模式）：每分钟扫描启用中的
// 排程，到点经与手动发送完全相同的链路（executeMultiReport：构建 PNG/统计表 → 渠道发送）。
// 到期判定为锚点口径（见 scheduleDue）：重启/宕机恢复后不重发；触发前先写
// last_run_at，防发送耗时跨分钟导致的重入与同锚点重复触发。

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"time"

	"go-mon/internal/storage"
)

// scheduleDue 判定排程是否到期（锚点口径，重启/恢复运行不重发）：
// daily 锚点 = 当天 hour:minute；weekly 锚点 = 最近一个 day_of_week(0=周日..6=周六) 的 hour:minute。
// 到期 = now 已过锚点 且 lastRun 早于该锚点（本周期尚未发送过）。
func scheduleDue(now, lastRun time.Time, frequency string, dayOfWeek, hour, minute int) bool {
	anchor := time.Date(now.Year(), now.Month(), now.Day(), hour, minute, 0, 0, now.Location())
	if frequency == "weekly" {
		// 回退到本周 day_of_week（0-6 天前）的同时刻锚点
		anchor = anchor.AddDate(0, 0, -((int(now.Weekday())-dayOfWeek+7)%7))
	}
	if now.Before(anchor) {
		return false
	}
	return lastRun.IsZero() || lastRun.Before(anchor)
}

// RunReportScheduler 报表定时调度循环（main 以 goroutine 启动），每分钟 tick。
func (s *Server) RunReportScheduler(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			s.runDueSchedules(ctx)
		}
	}
}

// runDueSchedules 扫描本分钟到期的排程并顺序执行（单实例假设，排程量小无需并发）。
func (s *Server) runDueSchedules(ctx context.Context) {
	schedules, err := s.store.ListReportSchedules(ctx)
	if err != nil {
		s.logger.Warn("report-scheduler: list schedules failed", "err", err)
		return
	}
	now := time.Now()
	for _, sc := range schedules {
		if !sc.Enabled {
			continue
		}
		last := time.Time{}
		if sc.LastRunAt != nil {
			last = *sc.LastRunAt
		}
		if !scheduleDue(now, last, sc.Frequency, sc.DayOfWeek, sc.Hour, sc.Minute) {
			continue
		}
		s.runSchedule(ctx, sc)
	}
}

// runSchedule 执行单个排程：先写 last_run_at（同锚点幂等 + 防重入），再走共用发送链路。
func (s *Server) runSchedule(ctx context.Context, sc storage.ReportSchedule) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	if err := s.store.SetScheduleRunStarted(ctx, sc.ID, time.Now()); err != nil {
		s.logger.Warn("report-scheduler: mark run started failed", "id", sc.ID, "err", err)
	}
	specs, err := parseScheduleDevices(sc.Devices)
	if err != nil {
		s.logger.Error("report-scheduler: parse devices failed", "id", sc.ID, "name", sc.Name, "err", err)
		_ = s.store.SetScheduleRunResult(ctx, sc.ID, false)
		return
	}
	s.logger.Info("report-scheduler: firing schedule", "id", sc.ID, "name", sc.Name)
	_, okCount, _, errMsg := s.executeMultiReport(runCtx, time.Duration(sc.WindowSec)*time.Second, specs, sc.ChannelIDs, sc.Note)
	ok := errMsg == "" && okCount > 0
	if errMsg != "" {
		s.logger.Warn("report-scheduler: schedule send failed", "id", sc.ID, "name", sc.Name, "err", errMsg)
	}
	if err := s.store.SetScheduleRunResult(ctx, sc.ID, ok); err != nil {
		s.logger.Warn("report-scheduler: mark run result failed", "id", sc.ID, "err", err)
	}
}

// parseScheduleDevices 解析排程 devices JSONB → 发送规格。
func parseScheduleDevices(raw json.RawMessage) ([]reportDeviceSpec, error) {
	var devs []struct {
		DeviceID   int64              `json:"device_id"`
		SeriesKeys []string           `json:"series_keys"`
		SeriesMeta []ReportSeriesMeta `json:"series_meta"`
	}
	if err := json.Unmarshal(raw, &devs); err != nil {
		return nil, err
	}
	specs := make([]reportDeviceSpec, 0, len(devs))
	for _, d := range devs {
		specs = append(specs, reportDeviceSpec{DeviceID: d.DeviceID, SeriesKeys: d.SeriesKeys, SeriesMeta: d.SeriesMeta})
	}
	return specs, nil
}

// ---------------------------------------------------------------------------
// 排程 CRUD API（权限沿用 reports:send）
// ---------------------------------------------------------------------------

// reportScheduleBody 排程新建/更新请求体（devices 与 POST /api/report/send 的 devices 同构）。
type reportScheduleBody struct {
	Name       string `json:"name"`
	Window     string `json:"window"` // duration 字符串（1h/24h/7d…），存 window_seconds
	Devices    []struct {
		DeviceID   int64              `json:"device_id"`
		SeriesKeys []string           `json:"series_keys"`
		SeriesMeta []ReportSeriesMeta `json:"series_meta"`
	} `json:"devices"`
	ChannelIDs []int64 `json:"channel_ids"`
	Note       string  `json:"note"`
	Frequency  string  `json:"frequency"` // daily | weekly
	DayOfWeek  int     `json:"day_of_week"`
	Hour       int     `json:"hour"`
	Minute     int     `json:"minute"`
	Enabled    *bool   `json:"enabled"` // PUT 时 nil=沿用原值
}

// scheduleFromBody 请求体 → 存储记录（校验失败返回错误文案，空串=通过）。
func scheduleFromBody(p reportScheduleBody) (storage.ReportSchedule, string) {
	if p.Name == "" {
		return storage.ReportSchedule{}, "请填写排程名称"
	}
	if len(p.Devices) == 0 {
		return storage.ReportSchedule{}, "请至少添加一个设备的图形"
	}
	if len(p.ChannelIDs) == 0 {
		return storage.ReportSchedule{}, "请至少选择一个发送渠道"
	}
	if p.Frequency != "daily" && p.Frequency != "weekly" {
		return storage.ReportSchedule{}, "frequency 仅支持 daily/weekly"
	}
	if p.Hour < 0 || p.Hour > 23 || p.Minute < 0 || p.Minute > 59 {
		return storage.ReportSchedule{}, "触发时刻非法（小时 0-23，分钟 0-59）"
	}
	if p.Frequency == "weekly" && (p.DayOfWeek < 0 || p.DayOfWeek > 6) {
		return storage.ReportSchedule{}, "day_of_week 仅支持 0（周日）- 6（周六）"
	}
	devsJSON, err := json.Marshal(p.Devices)
	if err != nil {
		return storage.ReportSchedule{}, err.Error()
	}
	enabled := true
	if p.Enabled != nil {
		enabled = *p.Enabled
	}
	return storage.ReportSchedule{
		Name:       p.Name,
		WindowSec:  int64(reportWindow(p.Window).Seconds()),
		Devices:    devsJSON,
		ChannelIDs: p.ChannelIDs,
		Note:       p.Note,
		Frequency:  p.Frequency,
		DayOfWeek:  p.DayOfWeek,
		Hour:       p.Hour,
		Minute:     p.Minute,
		Enabled:    enabled,
	}, ""
}

// handleListReportSchedules GET /api/report/schedules
func (s *Server) handleListReportSchedules(w http.ResponseWriter, r *http.Request) {
	schedules, err := s.store.ListReportSchedules(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	if schedules == nil { // 空表返回 [] 而非 null（对齐其余 List handler 的空清单守卫）
		schedules = []storage.ReportSchedule{}
	}
	writeJSON(w, http.StatusOK, schedules)
}

// handleCreateReportSchedule POST /api/report/schedules
func (s *Server) handleCreateReportSchedule(w http.ResponseWriter, r *http.Request) {
	var p reportScheduleBody
	if err := jsonDecode(r, &p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sc, errMsg := scheduleFromBody(p)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
		return
	}
	created, err := s.store.CreateReportSchedule(r.Context(), sc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, created)
}

// handleUpdateReportSchedule PUT /api/report/schedules/{id}
func (s *Server) handleUpdateReportSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	var p reportScheduleBody
	if err := jsonDecode(r, &p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	sc, errMsg := scheduleFromBody(p)
	if errMsg != "" {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": errMsg})
		return
	}
	sc.ID = id
	updated, err := s.store.UpdateReportSchedule(r.Context(), sc)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// handleDeleteReportSchedule DELETE /api/report/schedules/{id}
func (s *Server) handleDeleteReportSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	if err := s.store.DeleteReportSchedule(r.Context(), id); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

// handleRunReportSchedule POST /api/report/schedules/{id}/run 立即执行一次。
// 同样更新 last_run_at/last_ok：手动补跑后同锚点不再重复触发（口径与定时一致）。
func (s *Server) handleRunReportSchedule(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid id"})
		return
	}
	sc, err := s.store.GetReportSchedule(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "排程不存在"})
		return
	}
	specs, err := parseScheduleDevices(sc.Devices)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "排程 devices 配置解析失败: " + err.Error()})
		return
	}
	runCtx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	_ = s.store.SetScheduleRunStarted(r.Context(), sc.ID, time.Now())
	results, okCount, graphN, errMsg := s.executeMultiReport(runCtx, time.Duration(sc.WindowSec)*time.Second, specs, sc.ChannelIDs, sc.Note)
	_ = s.store.SetScheduleRunResult(r.Context(), sc.ID, errMsg == "" && okCount > 0)
	if errMsg != "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": errMsg, "results": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": okCount > 0, "sent": okCount, "graphs": graphN, "results": results})
}
