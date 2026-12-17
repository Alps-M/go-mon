package server

import (
	"errors"
	"net/http"
	"sort"
	"strconv"
	"time"

	"go-mon/internal/storage"
	"go-mon/internal/tsdb"
)

// uptimeDay 是在线热图的一天聚合结果（rate 为当日心跳均值，1=全天在线）。
type uptimeDay struct {
	Date    string  `json:"date"`
	Rate    float64 `json:"rate"`
	Samples int     `json:"samples"`
}

// handleDeviceUptime 返回设备最近 N 天按本地日聚合的在线率：
// GET /api/devices/{id}/uptime?days=90（N∈[1,365]，默认 90，非法回落默认）。
// 数据源为心跳 series d{id}/_heartbeat/up，QueryBatch 按跨度自动路由
// （≤2d raw / 更长 5m/1h 趋势）；无点日不输出（前端补灰格）。
func (s *Server) handleDeviceUptime(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	days := 90
	if v := r.URL.Query().Get("days"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 365 {
			days = n
		}
	}
	if _, err := s.store.GetDevice(r.Context(), deviceID); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
		} else {
			writeError(w, http.StatusInternalServerError, "load device failed")
		}
		return
	}
	to := time.Now()
	from := windowStart(days, to)
	pointsByKey, err := s.tsdb.QueryBatch(r.Context(), []string{tsdb.HeartbeatKey(deviceID)}, from, to, 0)
	if err != nil {
		s.logger.Warn("server: uptime query failed", "device", deviceID, "err", err)
		writeError(w, http.StatusInternalServerError, "uptime query failed")
		return
	}
	dayList, overall := aggregateUptimeDays(pointsByKey[tsdb.HeartbeatKey(deviceID)])
	writeJSON(w, http.StatusOK, map[string]any{
		"days":    dayList,
		"overall": overall,
		"from":    from.Format("2006-01-02"), // 实际窗口起点（自然日历对齐），前端按此渲染
	})
}

// windowStart 计算窗口起点（本地时区零点）。预设天数对齐自然日历：
// 7=本周一、30=本月 1 日、90=近三个自然月、180=近半年、365=近一年
// （均含当前月）；其余值保持滚动窗口 today-(days-1)，仅供 API 直调用。
func windowStart(days int, now time.Time) time.Time {
	m0 := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.Local)
	switch days {
	case 7:
		mondayOffset := (now.Day() - 1) - (int(now.Weekday())+6)%7 // 本周一（0=周日 → 偏移 6）
		return m0.AddDate(0, 0, mondayOffset)
	case 30:
		return m0
	case 90:
		return m0.AddDate(0, -2, 0)
	case 180:
		return m0.AddDate(0, -5, 0)
	case 365:
		return m0.AddDate(0, -11, 0)
	default:
		return m0.AddDate(0, 0, now.Day()-days)
	}
}

// aggregateUptimeDays 将心跳点按本地日聚合：rate = 日内均值。
// overall = 有数据日的日在线率等权均值——不能按点数加权：
// 查询跨 raw（1440 点/天）与趋势（5m 288 / 1h 24 点/天）两种密度源，
// 点数加权会让最近两天主导整体在线率。
func aggregateUptimeDays(points []tsdb.Point) ([]uptimeDay, float64) {
	type dayAgg struct {
		sum   float64
		count int
	}
	byDay := map[string]*dayAgg{}
	for _, p := range points {
		if !p.Valid {
			continue // gapfill 缺口点不计入聚合
		}
		key := p.TS.In(time.Local).Format("2006-01-02")
		agg := byDay[key]
		if agg == nil {
			agg = &dayAgg{}
			byDay[key] = agg
		}
		agg.sum += p.Value
		agg.count++
	}
	out := make([]uptimeDay, 0, len(byDay))
	for date, agg := range byDay {
		out = append(out, uptimeDay{Date: date, Rate: agg.sum / float64(agg.count), Samples: agg.count})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date < out[j].Date })
	var overall float64
	if len(out) > 0 {
		var daySum float64
		for _, d := range out {
			daySum += d.Rate
		}
		overall = daySum / float64(len(out))
	}
	return out, overall
}
