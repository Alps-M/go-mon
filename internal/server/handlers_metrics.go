package server

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/tsdb"
)

// handleGetRetention 返回数据保留策略（天）。
// 模板编辑器据此展示每个指标的有效保存时长（history_days 未配置时回退 raw_days）。
func (s *Server) handleGetRetention(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]int{
		"raw_days":         s.Retention.RawDays,
		"five_min_days":    s.Retention.FiveMinDays,
		"one_hour_days":    s.Retention.OneHourDays,
		"compression_days": s.Retention.CompressionDays,
	})
}

// handleUpdateRetention 更新数据保留策略（Web 设置页）：
// 校验 → settings 持久化 → alter_job 在线生效（无需重启）→ 返回生效值。
// 注意：调小保留天数会使后台 job 下轮删除超期数据且不可恢复（前端确认提示）。
func (s *Server) handleUpdateRetention(w http.ResponseWriter, r *http.Request) {
	var req map[string]int
	if err := jsonDecode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	cfg := tsdb.RetentionConfig{
		RawDays:         req["raw_days"],
		FiveMinDays:     req["five_min_days"],
		OneHourDays:     req["one_hour_days"],
		CompressionDays: req["compression_days"],
	}
	for name, v := range map[string]int{
		"raw_days":         cfg.RawDays,
		"five_min_days":    cfg.FiveMinDays,
		"one_hour_days":    cfg.OneHourDays,
		"compression_days": cfg.CompressionDays,
	} {
		if v <= 0 || v > 3650 {
			writeError(w, http.StatusBadRequest, name+" must be in [1, 3650]")
			return
		}
	}
	if err := tsdb.SaveRetention(r.Context(), s.store.Pool(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "save retention failed")
		return
	}
	if err := tsdb.ApplyRetentionPolicies(r.Context(), s.store.Pool(), cfg); err != nil {
		writeError(w, http.StatusInternalServerError, "apply retention policies failed")
		return
	}
	s.Retention = cfg
	s.logger.Info("server: retention policy updated",
		"raw_days", cfg.RawDays, "five_min_days", cfg.FiveMinDays,
		"one_hour_days", cfg.OneHourDays, "compression_days", cfg.CompressionDays)
	writeJSON(w, http.StatusOK, map[string]int{
		"raw_days":         cfg.RawDays,
		"five_min_days":    cfg.FiveMinDays,
		"one_hour_days":    cfg.OneHourDays,
		"compression_days": cfg.CompressionDays,
	})
}

// seriesView 是 series 列表项：key 解析后的元信息 + 最新值。
// Label/Name/Unit 为模板展示元数据（实例别名/卡片指标名/单位），无模板数据时为空。
type seriesView struct {
	Key       string            `json:"key"`
	Group     string            `json:"group"`
	Symbol    string            `json:"symbol"`
	Instance  string            `json:"instance"`
	Labels    map[string]string `json:"labels"`
	Value     *float64          `json:"value"`
	TextValue string            `json:"text_value"`
	TS        time.Time         `json:"ts"`
	Label     string            `json:"label,omitempty"`
	Name      string            `json:"name,omitempty"`
	Unit      string            `json:"unit,omitempty"`
}

// handleListSeries 返回设备当前全部 series 及其最新值。
// 数据源为 current_value 表；从未上报的设备返回空列表。
func (s *Server) handleListSeries(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	values, err := s.store.ListCurrentValues(r.Context(), deviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list series failed")
		return
	}
	metas := newMetricMetaCache(s, r.Context())
	meta := metas.get(deviceID)
	out := make([]seriesView, 0, len(values))
	for _, cv := range values {
		group, symbol, instance := parseSeriesKey(cv.SeriesKey)
		key := group + "/" + symbol
		out = append(out, seriesView{
			Key:       cv.SeriesKey,
			Group:     group,
			Symbol:    symbol,
			Instance:  instance,
			Labels:    cv.Labels,
			Value:     cv.Value,
			TextValue: cv.TextValue,
			TS:        cv.TS,
			Label:     instanceLabel(cv, meta.GroupLabels[group]),
			Name:      meta.Names[key],
			Unit:      meta.Units[key],
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// 两种批量查询端点的单请求 keys 上限：GET /metrics 受 URL 长度约束保留 32；
// POST /metrics/query 由 body 携带 keys，放宽到 512（spark 列/卡片网格单页大批量场景）。
const (
	maxQueryKeysGet  = 32
	maxQueryKeysPost = 512
)

// handleQueryMetrics 查询若干 series 的历史区间：
// /api/devices/{id}/metrics?from=<unix>&to=<unix>&keys=k1,k2&max=600
// 数据源按跨度路由（raw / 5m 趋势 / 1h 趋势 + raw 尾部），批量单 SQL 消除 N+1。
// GET 形式受 URL 长度约束，单请求 keys 上限 32；大批量查询请用 POST /metrics/query。
func (s *Server) handleQueryMetrics(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	q := r.URL.Query()
	from, to, err := parseRange(q.Get("from"), q.Get("to"))
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	keys := strings.Split(q.Get("keys"), ",")
	if len(keys) == 0 || keys[0] == "" {
		writeError(w, http.StatusBadRequest, "keys is required")
		return
	}
	if len(keys) > maxQueryKeysGet {
		writeError(w, http.StatusBadRequest, "too many keys (max 32)")
		return
	}
	maxPoints := 600
	if v := q.Get("max"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			maxPoints = clampMaxPoints(n)
		}
	}
	s.querySeries(w, r, deviceID, keys, from, to, maxPoints)
}

// metricsBatchReq 是 POST /api/devices/{id}/metrics/query 的请求体。
// from/to 为 unix 秒（0 表示缺省：to=now、from=to-1h）；max 为单 key 最大点数（0 缺省 600）。
type metricsBatchReq struct {
	From int64    `json:"from"`
	To   int64    `json:"to"`
	Keys []string `json:"keys"`
	Max  int      `json:"max"`
}

// handleQueryMetricsBatch 批量查询若干 series 的历史区间（POST body 携带 keys，无 URL 长度限制）：
// POST /api/devices/{id}/metrics/query  {"from":..,"to":..,"keys":[..],"max":..}
// 请求/响应结构与 GET /metrics 完全一致，单请求 keys 上限放宽到 512，
// 供 spark 列、卡片网格等单页大批量 keys 的场景一次请求完成。
func (s *Server) handleQueryMetricsBatch(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	var req metricsBatchReq
	if err := jsonDecode(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Keys) == 0 {
		writeError(w, http.StatusBadRequest, "keys is required")
		return
	}
	if len(req.Keys) > maxQueryKeysPost {
		writeError(w, http.StatusBadRequest, "too many keys (max 512)")
		return
	}
	fromStr, toStr := "", ""
	if req.From > 0 {
		fromStr = strconv.FormatInt(req.From, 10)
	}
	if req.To > 0 {
		toStr = strconv.FormatInt(req.To, 10)
	}
	from, to, err := parseRange(fromStr, toStr)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	s.querySeries(w, r, deviceID, req.Keys, from, to, clampMaxPoints(req.Max))
}

// cleanMetricKeys 清洗批量查询的 series keys：trim/去空/去重，并校验归属设备前缀。
func cleanMetricKeys(deviceID int64, keys []string) ([]string, error) {
	// 校验 keys 归属该设备，避免跨设备读取。
	prefix := "d" + strconv.FormatInt(deviceID, 10) + "/"
	clean := make([]string, 0, len(keys))
	seen := make(map[string]bool, len(keys))
	for _, key := range keys {
		key = strings.TrimSpace(key)
		if key == "" || seen[key] {
			continue
		}
		if !strings.HasPrefix(key, prefix) {
			return nil, errors.New("key does not belong to device: " + key)
		}
		seen[key] = true
		clean = append(clean, key)
	}
	return clean, nil
}

// clampMaxPoints 钳制单 key 最大点数到 [1, 4000]，非法值回退默认 600。
func clampMaxPoints(n int) int {
	if n > 0 && n <= 4000 {
		return n
	}
	return 600
}

// querySeries GET/POST 查询端点的共享核心：清洗 keys → 批量区间查询 → {series} 写回。
// 清洗/查询失败时直接写 4xx/5xx 并返回 false。
func (s *Server) querySeries(w http.ResponseWriter, r *http.Request, deviceID int64, keys []string, from, to time.Time, maxPoints int) bool {
	clean, err := cleanMetricKeys(deviceID, keys)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return false
	}
	pointsByKey, err := s.tsdb.QueryBatch(r.Context(), clean, from, to, maxPoints)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "query metrics failed")
		return false
	}
	series := make(map[string][]pointView, len(clean))
	for _, key := range clean {
		points := pointsByKey[key]
		views := make([]pointView, 0, len(points))
		for _, p := range points {
			if !p.Valid {
				// 服务端 gapfill 补出的缺口点：v 为 null，前端按断线渲染。
				views = append(views, pointView{TS: p.TS.Unix()})
				continue
			}
			views = append(views, pointView{TS: p.TS.Unix(), V: &p.Value, Lo: p.Min, Hi: p.Max})
		}
		series[key] = views
	}
	writeJSON(w, http.StatusOK, map[string]any{"series": series})
	return true
}

// pointView 是历史查询的单个点：ts 恒有；v/lo(min)/hi(max) 可空（缺口点 v=null）。
type pointView struct {
	TS int64    `json:"ts"`
	V  *float64 `json:"v"`
	Lo *float64 `json:"lo,omitempty"`
	Hi *float64 `json:"hi,omitempty"`
}

// parseRange 解析 unix 秒区间，to 缺省为当前时间，from 缺省为 to 前 1 小时。
func parseRange(fromStr, toStr string) (time.Time, time.Time, error) {
	to := time.Now()
	if toStr != "" {
		sec, err := strconv.ParseInt(toStr, 10, 64)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("invalid 'to'")
		}
		to = time.Unix(sec, 0)
	}
	from := to.Add(-time.Hour)
	if fromStr != "" {
		sec, err := strconv.ParseInt(fromStr, 10, 64)
		if err != nil {
			return time.Time{}, time.Time{}, errors.New("invalid 'from'")
		}
		from = time.Unix(sec, 0)
	}
	if !from.Before(to) {
		return time.Time{}, time.Time{}, errors.New("'from' must be before 'to'")
	}
	return from, to, nil
}

// parseSeriesKey 拆解 "d{id}/{group}/{symbol}[/{instance}]"。
func parseSeriesKey(key string) (group, symbol, instance string) {
	parts := strings.SplitN(key, "/", 4)
	if len(parts) < 3 {
		return "", key, ""
	}
	group = parts[1]
	symbol = parts[2]
	if len(parts) == 4 {
		instance = parts[3]
	}
	return group, symbol, instance
}

// parseIDParam 解析路径中的设备 ID。
func parseIDParam(w http.ResponseWriter, r *http.Request) (int64, bool) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid device id")
		return 0, false
	}
	return id, true
}
