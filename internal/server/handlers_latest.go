package server

import (
	"net/http"
	"strconv"
	"strings"

	"go-mon/internal/storage"
)

// latestView 是最新数据页的一行：series 元信息 + 最新值 + 设备名。
type latestView struct {
	seriesView
	DeviceName string `json:"device_name"`
}

// parseIDList 解析逗号分隔的 ID 列表（空串/非法项忽略，去重保序）。
func parseIDList(s string) []int64 {
	if s == "" {
		return nil
	}
	var out []int64
	seen := map[int64]bool{}
	for _, part := range strings.Split(s, ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(part), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// parseList 解析逗号分隔的字符串列表（trim/去空/去重保序）。
func parseList(s string) []string {
	if s == "" {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(s, ",") {
		v := strings.TrimSpace(part)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// handleListCollectionIssues 返回采集异常登记（到期采集却持续无样本产出的指标）。
// GET /api/collection-issues — 最新数据页统一警示横幅数据源；空数组表示无异常。
func (s *Server) handleListCollectionIssues(w http.ResponseWriter, r *http.Request) {
	issues, err := s.store.ListCollectionIssues(r.Context())
	if err != nil {
		s.logger.Warn("server: list collection issues failed", "err", err)
		writeError(w, http.StatusInternalServerError, "list collection issues failed")
		return
	}
	writeJSON(w, http.StatusOK, issues)
}

// handleLatestData 跨设备最新采集值（最新数据页）：
// GET /api/latest-data?devices=1,2&groups=iface,cpu&q=&stale_min=30&limit=2000
// 数据源为 current_value 表（复用 instances 防幽灵行过滤），按设备名 + series_key 排序。
func (s *Server) handleLatestData(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit := 0
	if v := q.Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	// 服务端钳制，防止一次拉爆：[1, 5000]，缺省 2000
	if limit <= 0 || limit > 5000 {
		limit = 2000
	}
	staleMin := 0
	if v := q.Get("stale_min"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			staleMin = n
		}
	}
	values, err := s.store.ListLatestValues(r.Context(), storage.LatestFilter{
		DeviceIDs: parseIDList(q.Get("devices")),
		Groups:    parseList(q.Get("groups")),
		Q:         strings.TrimSpace(q.Get("q")),
		StaleMin:  staleMin,
		Limit:     limit,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list latest data failed")
		return
	}
	metas := newMetricMetaCache(s, r.Context())
	out := make([]latestView, 0, len(values))
	for _, lv := range values {
		group, symbol, instance := parseSeriesKey(lv.SeriesKey)
		key := group + "/" + symbol
		meta := metas.get(lv.DeviceID)
		out = append(out, latestView{
			seriesView: seriesView{
				Key:       lv.SeriesKey,
				Group:     group,
				Symbol:    symbol,
				Instance:  instance,
				Labels:    lv.Labels,
				Value:     lv.Value,
				TextValue: lv.TextValue,
				TS:        lv.TS,
				Label:     instanceLabel(lv.CurrentValue, meta.GroupLabels[group]),
				Name:      meta.Names[key],
				Unit:      meta.Units[key],
			},
			DeviceName: lv.DeviceName,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

// handleLatestGroups 返回 current_value 现存的指标组名（最新数据页过滤下拉选项）。
// 可选 devices=1,2 参数：仅返回这些设备拥有的指标组（级联过滤）。
func (s *Server) handleLatestGroups(w http.ResponseWriter, r *http.Request) {
	groups, err := s.store.ListLatestGroups(r.Context(), parseIDList(r.URL.Query().Get("devices")))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list latest groups failed")
		return
	}
	writeJSON(w, http.StatusOK, groups)
}
