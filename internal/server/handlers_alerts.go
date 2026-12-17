package server

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/alerting"
	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

// handleListAlertRules 返回全部告警规则（只读概览：触发器全部在模板中定义，
// 经模板保存随 triggers 段同步进来；编辑入口 → /templates/:id/triggers）。
// 历史 POST/PUT/DELETE /api/alerts/rules 已随"独立触发器"一并下线。
func (s *Server) handleListAlertRules(w http.ResponseWriter, r *http.Request) {
	rules, err := s.store.ListAlertRules(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list alert rules failed")
		return
	}
	// 分页（C-4）：?page=N&page_size=M 截取窗口，未传参全量返回（兼容）。
	rules, total := applyPageSlice(r, rules)
	if rules == nil {
		rules = []domain.AlertRule{}
	}
	setPageHeaders(w, r, total)
	writeJSON(w, http.StatusOK, rules)
}

// handleListActiveAlerts 返回当前活跃的告警事件。
func (s *Server) handleListActiveAlerts(w http.ResponseWriter, r *http.Request) {
	alerts, err := s.store.ListActiveAlerts(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list active alerts failed")
		return
	}
	// 数据面过滤（scope=groups 的用户只见授权设备的告警事件）。
	if set, limited := scopeDeviceSet(r); limited {
		filtered := alerts[:0]
		for _, a := range alerts {
			if set[a.DeviceID] {
				filtered = append(filtered, a)
			}
		}
		alerts = filtered
	}
	// 可读指标名翻译：series_key 尾段是 ifIndex/MAC 等内部索引，直接展示
	// 难以定位问题接口；翻译为「组.符号 [实例标签]」（标签逻辑与最新数据页一致）。
	s.annotateMetricLabels(r.Context(), alerts)
	if alerts == nil {
		alerts = []domain.AlertEvent{}
	}
	writeJSON(w, http.StatusOK, alerts)
}

// annotateMetricLabels 为告警事件补充可读指标名（组.符号 [实例标签]）。
// 实例标签取 current_value.labels 的 discovery 宏值（instanceLabel：ifname →
// 任意发现宏 → 系列尾段）；事件指标的实时行已不存在时回退原始尾段。
func (s *Server) annotateMetricLabels(ctx context.Context, alerts []domain.AlertEvent) {
	if len(alerts) == 0 {
		return
	}
	// 事件涉及的设备集合（去重）。
	devIDs := make([]int64, 0, len(alerts))
	seen := map[int64]bool{}
	for _, a := range alerts {
		if !seen[a.DeviceID] {
			seen[a.DeviceID] = true
			devIDs = append(devIDs, a.DeviceID)
		}
	}
	cvMap := map[string]storage.CurrentValue{}
	for _, id := range devIDs {
		cvs, err := s.store.ListCurrentValues(ctx, id)
		if err != nil {
			continue // 单设备实时值读取失败不阻塞列表，回退原始 series_key
		}
		for _, cv := range cvs {
			cvMap[cv.SeriesKey] = cv
		}
	}
	for i := range alerts {
		a := &alerts[i]
		group, symbol, instance := parseSeriesKey(a.SeriesKey)
		if group == "" {
			continue // 非标准 series key（如测试事件），保留原文
		}
		// 组/指标用斜杠分隔（对齐 README「展示指标宏」{设备名:组/指标[/实例]} 的组/指标段），
		// 前端按 formatSeriesRef 拼设备名宏 + 方括号实例标签展示。
		name := group + "/" + symbol
		if instance != "" {
			label := instance
			if cv, ok := cvMap[a.SeriesKey]; ok {
				if l := instanceLabel(cv, ""); l != "" {
					label = l
				}
			}
			name += " [" + label + "]"
		}
		a.MetricLabel = name
	}
}

// handleHistoryCount 历史事件计数（数据面 scope 过滤同列表口径）：
// 页面加载即预取数量，历史页签按钮无需先加载 200 条列表才显示真实数字。
func (s *Server) handleHistoryCount(w http.ResponseWriter, r *http.Request) {
	var ids []int64
	if set, limited := scopeDeviceSet(r); limited {
		ids = make([]int64, 0, len(set))
		for id := range set {
			ids = append(ids, id)
		}
	}
	n, err := s.store.CountResolvedAlertEvents(r.Context(), ids)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "count alert history failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]int64{"count": n})
}

// handleListAlertHistory 返回已恢复的历史告警事件（?limit=N，默认 200），
// 供告警页「历史」视图：与活跃问题同结构，指标翻译/数据面过滤复用。
func (s *Server) handleListAlertHistory(w http.ResponseWriter, r *http.Request) {
	limit := 0
	if v := r.URL.Query().Get("limit"); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			limit = n
		}
	}
	alerts, err := s.store.ListResolvedAlerts(r.Context(), limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list alert history failed")
		return
	}
	if set, limited := scopeDeviceSet(r); limited {
		filtered := alerts[:0]
		for _, a := range alerts {
			if set[a.DeviceID] {
				filtered = append(filtered, a)
			}
		}
		alerts = filtered
	}
	s.annotateMetricLabels(r.Context(), alerts)
	if alerts == nil {
		alerts = []domain.AlertEvent{}
	}
	writeJSON(w, http.StatusOK, alerts)
}

// handleDeleteAlertHistory 手动删除一条历史告警记录（历史视图管理功能）。
// 仅允许删除已恢复的记录（存储层约束），避免活跃问题被误删绕过确认/关闭链路。
func (s *Server) handleDeleteAlertHistory(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert event id")
		return
	}
	ok, err := s.store.DeleteAlertEvent(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete alert history failed")
		return
	}
	if !ok {
		writeError(w, http.StatusNotFound, "alert history not found or still active")
		return
	}
	s.store.LogOperation(r.Context(), s.currentUsername(r), "delete", "alert_history", strconv.FormatInt(id, 10), "", r.RemoteAddr)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAlertAnnotations 返回某设备在时间窗内相交的告警事件（图表告警标记，F-1）。
// from/to 为 unix 秒（与指标查询同口径）；活跃事件视为延伸至今，只要开始时间在
// 窗口右端之前即返回，由前端把区间色带裁剪到窗口内绘制。
func (s *Server) handleAlertAnnotations(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	deviceID, err := strconv.ParseInt(q.Get("device_id"), 10, 64)
	if err != nil || deviceID <= 0 {
		writeError(w, http.StatusBadRequest, "device_id is required")
		return
	}
	from, err1 := strconv.ParseInt(q.Get("from"), 10, 64)
	to, err2 := strconv.ParseInt(q.Get("to"), 10, 64)
	if err1 != nil || err2 != nil || to <= from {
		writeError(w, http.StatusBadRequest, "from/to (unix seconds) are required and to must be after from")
		return
	}
	if to-from > 400*86400 {
		writeError(w, http.StatusBadRequest, "time window too large (max 400 days)")
		return
	}
	// 数据面 scope：受限用户查未授权设备直接返回空集（与列表过滤同口径，不泄露存在性）。
	if set, limited := scopeDeviceSet(r); limited && !set[deviceID] {
		writeJSON(w, http.StatusOK, []domain.AlertEvent{})
		return
	}
	events, err := s.store.ListAlertEventsInWindow(r.Context(), deviceID,
		time.Unix(from, 0), time.Unix(to, 0), 500)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list alert annotations failed")
		return
	}
	s.annotateMetricLabels(r.Context(), events)
	if events == nil {
		events = []domain.AlertEvent{}
	}
	writeJSON(w, http.StatusOK, events)
}

// handleCloseAlertEvent 手动关闭告警问题（Zabbix Manual close）。
// 仅对开放手动关闭（manual_close=true / 恢复模式 none）的触发器允许，
// 权限判定由 alerting 引擎（ProblemCloser）执行并记账防复活。
func (s *Server) handleCloseAlertEvent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert event id")
		return
	}
	if s.ProblemClose == nil {
		writeError(w, http.StatusNotImplemented, "manual close unavailable (engine not wired)")
		return
	}
	ev, err := s.store.GetAlertEventByID(r.Context(), id)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "alert event not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "get alert event failed")
	default:
		if err := s.ProblemClose.CloseProblem(r.Context(), ev.RuleID, ev.SeriesKey); err != nil {
			switch err {
			case alerting.ErrManualCloseNotAllowed:
				writeError(w, http.StatusConflict, "manual close not allowed for this trigger")
			case storage.ErrNotFound:
				writeError(w, http.StatusNotFound, "alert event not found")
			default:
				writeError(w, http.StatusInternalServerError, "close alert event failed")
			}
			return
		}
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// handleAckAlertEvent 人工确认告警事件（Zabbix acknowledge 语义）：
// 记录认领人与备注，不改变事件状态；仅 pending/firing 事件可确认。
func (s *Server) handleAckAlertEvent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert event id")
		return
	}
	var p struct {
		Note string `json:"note"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	user := s.currentUsername(r)
	switch err := s.store.AcknowledgeAlertEvent(r.Context(), id, user, p.Note); {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "alert event not found or already resolved")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "acknowledge alert event failed")
	default:
		s.store.LogOperation(r.Context(), user, "alert.ack", "alert_event",
			strconv.FormatInt(id, 10), p.Note, r.RemoteAddr)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// validateAlertAction 校验动作字段：事件源、条件与操作的枚举合法性。
// 条件列表为空合法（匹配全部事件）；操作列表为空时旧字段兜底。
func validateAlertAction(a *domain.AlertAction) string {
	switch a.EventSource {
	case "", domain.EventSourceTrigger:
		a.EventSource = domain.EventSourceTrigger
	case domain.EventSourceDiscovery:
	default:
		return "event_source must be trigger or discovery"
	}
	if a.CalcType != "any" {
		a.CalcType = "all"
	}
	validCondTypes := map[string]bool{
		domain.CondTypeSeverity: true, domain.CondTypeDeviceGroup: true,
		domain.CondTypeGroupName: true, domain.CondTypeTemplateName: true,
		domain.CondTypeRuleName: true, domain.CondTypeTarget: true,
		domain.CondTypeAgent: true, domain.CondTypeHost: true,
	}
	for _, c := range a.Conditions {
		if !validCondTypes[c.Type] {
			return "unknown condition type: " + c.Type
		}
		switch c.Op {
		case "eq", "neq", "ge", "like":
		default:
			return "condition op must be one of: eq, neq, ge, like"
		}
		if c.Value == "" {
			return "condition value is required"
		}
	}
	for i := range a.Operations {
		op := &a.Operations[i]
		if op.Type == "" {
			op.Type = domain.OpTypeNotify
		}
		if op.Type != domain.OpTypeNotify {
			return "operation type must be notify"
		}
		if strings.TrimSpace(op.Delay) != "" {
			if d, err := time.ParseDuration(op.Delay); err != nil || d < 0 {
				return "operation delay must be a duration like 15m / 1h"
			}
		}
		if strings.TrimSpace(op.Interval) != "" {
			if d, err := time.ParseDuration(op.Interval); err != nil || d <= 0 {
				return "operation interval must be a duration like 30m"
			}
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// 告警渠道 handlers
// ---------------------------------------------------------------------------

func (s *Server) handleListAlertChannels(w http.ResponseWriter, r *http.Request) {
	chs, err := s.store.ListAlertChannels(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list alert channels failed")
		return
	}
	if chs == nil {
		chs = []domain.AlertChannel{}
	}
	// 敏感字段掩码回显（******）：明文仅内部发送/测试使用（参考 Zabbix media type）。
	out := make([]domain.AlertChannel, len(chs))
	for i, c := range chs {
		out[i] = s.store.MaskAlertChannel(c)
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleCreateAlertChannel(w http.ResponseWriter, r *http.Request) {
	var p domain.AlertChannel
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.Name == "" || p.Type == "" {
		writeError(w, http.StatusBadRequest, "name and type are required")
		return
	}
	p.Enabled = true
	id, err := s.store.CreateAlertChannel(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create alert channel failed")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) handleUpdateAlertChannel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert channel id")
		return
	}
	var p domain.AlertChannel
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	err = s.store.UpdateAlertChannel(r.Context(), id, p)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "alert channel not found")
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) handleDeleteAlertChannel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert channel id")
		return
	}
	err = s.store.DeleteAlertChannel(r.Context(), id)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "alert channel not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "delete alert channel failed")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// ---------------------------------------------------------------------------
// 告警动作 handlers
// ---------------------------------------------------------------------------

func (s *Server) handleListAlertActions(w http.ResponseWriter, r *http.Request) {
	acts, err := s.store.ListAlertActions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list alert actions failed")
		return
	}
	if acts == nil {
		acts = []domain.AlertAction{}
	}
	writeJSON(w, http.StatusOK, acts)
}

func (s *Server) handleCreateAlertAction(w http.ResponseWriter, r *http.Request) {
	var p domain.AlertAction
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if msg := validateAlertAction(&p); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	p.Enabled = true
	id, err := s.store.CreateAlertAction(r.Context(), p)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create alert action failed: "+err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) handleUpdateAlertAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert action id")
		return
	}
	var p domain.AlertAction
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if msg := validateAlertAction(&p); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	err = s.store.UpdateAlertAction(r.Context(), id, p)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "alert action not found")
	case err != nil:
		writeError(w, http.StatusBadRequest, err.Error())
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

func (s *Server) handleDeleteAlertAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert action id")
		return
	}
	err = s.store.DeleteAlertAction(r.Context(), id)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "alert action not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "delete alert action failed")
	default:
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}

// handleTestAlertChannel 测试告警渠道可用性（参考 Zabbix Media Type Test）：
// 用该渠道配置发送一条模拟告警消息，返回发送结果与渠道响应。
// 请求体可选自定义 message，缺省用内置测试载荷。
func (s *Server) handleTestAlertChannel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid alert channel id")
		return
	}
	ch, err := s.store.GetAlertChannel(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "alert channel not found")
		return
	}
	// 可编辑测试内容（参考 Zabbix 测试弹窗）：自定义消息正文 + 可选宏模板
	// + 可选真实设备数据（device_id 命中时用该设备最新指标与时间段图表数据构造载荷）。
	var p struct {
		Message  string `json:"message"`   // 自定义正文文本（直接作为 Summary）
		TitleTpl string `json:"title_tpl"` // 可选宏模板标题（如 {{EVENT.STATUS}}: {{TRIGGER.NAME}}）
		BodyTpl  string `json:"body_tpl"`  // 可选宏模板正文
		DeviceID int64  `json:"device_id"` // 可选：真实设备测试
		Window   string `json:"window"`    // 图表时间窗（1h/6h/24h，默认 1h）
		DryRun   bool   `json:"dry_run"`   // 仅渲染宏预览，不实际发送
		// Send 显式发送标志：为 true 才真实发送。
		// 安全兜底（防旧缓存前端误发）：预览请求（编辑防抖触发）不带该标志，
		// 一律按 dry_run 处理——只有用户点击"发送测试"按钮才带 send:true。
		Send bool `json:"send"`
	}
	_ = jsonDecode(r, &p)

	// 构造测试告警载荷：复用真实 AlertPayload 结构，状态=firing，标记为测试。
	payload := domain.AlertPayload{
		RuleName:   "测试告警",
		Severity:   domain.AlertSeverityInfo,
		State:      domain.AlertStateFiring,
		DeviceName: "测试设备",
		DeviceHost: "test-host",
		GroupName:  "test-group",
		SeriesKey:  "test/series/0",
		Instance:   "test-instance",
		Value:      func() *float64 { v := 42.0; return &v }(),
		Threshold:  100,
		Operator:   domain.AlertOpGT,
		Timestamp:  time.Now(),
		Summary:    "【测试】这是一条渠道测试消息，收到说明渠道配置正确",
		Duration:   "0s",
	}
	if p.Message != "" {
		payload.Summary = "【测试】" + p.Message
	}

	// 真实设备数据测试：设备名/主机/最新指标/时间段图表数据全部取真实值。
	pointsCount := 0
	if p.DeviceID > 0 {
		if d, err := s.store.GetDevice(r.Context(), p.DeviceID); err == nil {
			payload.DeviceName = d.Name
			payload.DeviceHost = d.Host
			payload.DeviceID = d.ID
			payload.GraphURL = alerting.GraphURLFor(s.ExternalURL, d.ID)
		} else {
			result := map[string]any{"ok": false, "error": "所选设备不存在或已删除", "logs": []string{}}
			writeJSON(w, http.StatusOK, result)
			return
		}
		// 优先从设备卡片 chart series 取第一个有实时值的指标（确保有单位），
		// 回退到 pickTestSeries（任意数值指标，单位可能为空）。
		// 用完整设备对象（含 TemplateIDs），否则 buildDeviceCardsView 无法加载模板卡片→单位丢失
		fullDev, _ := s.store.GetDevice(r.Context(), p.DeviceID)
		cardsView := s.buildDeviceCardsView(r.Context(), fullDev)
		cvMap := map[string]storage.CurrentValue{}
		if cvs, err := s.store.ListCurrentValues(r.Context(), p.DeviceID); err == nil {
			for _, c := range cvs {
				cvMap[c.SeriesKey] = c
			}
		}
		var pick *storage.CurrentValue
		for _, c := range cardsView.Cards {
			if c.Type != "chart" {
				continue
			}
			for _, sv := range c.Series {
				for _, k := range sv.Keys {
					if cv, ok := cvMap[k]; ok && cv.Value != nil {
						pick = &cv
						payload.SeriesUnit = sv.Unit
						break
					}
				}
				if pick != nil {
					break
				}
			}
			if pick != nil {
				break
			}
		}
		if pick == nil {
			if cvs, err := s.store.ListCurrentValues(r.Context(), p.DeviceID); err == nil && len(cvs) > 0 {
				pick = pickTestSeries(cvs)
			}
		}
		if pick != nil {
			payload.SeriesKey = pick.SeriesKey
			payload.Value = pick.Value
			// Instance 与真实告警同格式（组/指标 [实例标签]，见引擎 buildPayload）
			lbl := instanceLabel(*pick, "")
			if g, sym, inst := parseSeriesKey(pick.SeriesKey); g != "" {
				if lbl == "" {
					lbl = inst
				}
				if lbl != "" {
					lbl = " [" + lbl + "]"
				}
				payload.Instance = g + "/" + sym + lbl
			} else {
				payload.Instance = lbl
			}
			payload.Summary = fmt.Sprintf("【测试】%s %s 当前值 %s（真实数据）",
				payload.DeviceName, payload.Instance, alerting.CompactUnit(*pick.Value, payload.SeriesUnit))
		} else {
			payload.Summary += "（设备暂无实时值，图表数据为空）"
		}
		// 时间段图表数据（邮件附图 + 前端回显点数）。
		win := time.Hour
		if p.Window != "" {
			if d, err := time.ParseDuration(p.Window); err == nil && d > 0 {
				win = d
			}
		}
		if s.tsdb != nil && payload.SeriesKey != "" {
			now := time.Now()
			if pts, err := s.tsdb.QueryBatch(r.Context(), []string{payload.SeriesKey}, now.Add(-win), now, 60); err == nil {
				out := make([]domain.AlertPoint, 0, len(pts[payload.SeriesKey]))
				for _, pt := range pts[payload.SeriesKey] {
					if !pt.Valid {
						continue
					}
					out = append(out, domain.AlertPoint{TS: pt.TS.Unix(), V: pt.Value})
				}
				payload.Points = out
				pointsCount = len(out)
			}
		}
	}
	// 宏模板渲染（测试模板效果），渲染结果回传前端预览。
	// 未传模板时按 渠道场景模板 > 内置默认 渲染（与 sender 实际发送同源），
	// 保证「实际发送的内容」与通知日志记录的内容一致（此前日志记空串）。
	renderedTitle, renderedBody := "", ""
	if p.TitleTpl != "" || p.BodyTpl != "" {
		renderedTitle, renderedBody = alerting.RenderMessage(p.TitleTpl, p.BodyTpl, payload)
	} else {
		renderedTitle, renderedBody = alerting.RenderChannelFallback(domain.AlertAction{}, ch, payload)
	}
	payload.MessageTitle, payload.MessageBody = renderedTitle, renderedBody

	// 图表预览（data URL）：与邮件实际内嵌的 PNG 同源渲染（600×240），前端测试弹窗回显。
	chartURL := chartDataURL(&payload)

	// 实时预览（dry_run）：只做宏渲染与数据组装，不触发渠道发送。
	// 未显式携带 send:true 的请求一律视为预览（防旧缓存前端在预览时误发邮件）。
	if p.DryRun || !p.Send {
		title, body := alerting.RenderMessage(p.TitleTpl, p.BodyTpl, payload)
		writeJSON(w, http.StatusOK, map[string]any{
			"dry_run":        true,
			"rendered_title": title,
			"rendered_body":  body,
			"points_count":   pointsCount,
			"series_key":     payload.SeriesKey,
			"summary":        payload.Summary,
			"chart":          chartURL,
		})
		return
	}
	_ = pointsCount
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var logs []string
	step := func(s string) {
		logs = append(logs, fmt.Sprintf("[%s] %s", time.Now().Format("15:04:05"), s))
	}
	step(fmt.Sprintf("开始测试渠道 %q（类型 %s）", ch.Name, ch.Type))
	if pointsCount > 0 {
		if ch.AttachGraph {
			step(fmt.Sprintf("已获取 %s 最近 %s 图表数据 %d 点（邮件将内嵌 PNG 图表）", payload.SeriesKey, p.Window, pointsCount))
		} else {
			step(fmt.Sprintf("已获取 %s 最近 %s 图表数据 %d 点（渠道已关闭附图，邮件不内嵌图表）", payload.SeriesKey, p.Window, pointsCount))
		}
	}
	// 发送测试（panic 防护：渠道渲染/SMTP 过程异常不应打挂整个请求——
	// 否则前端只拿到 500/空响应，无法得知失败在哪一步）。
	err = func() (sendErr error) {
		defer func() {
			if rec := recover(); rec != nil {
				sendErr = fmt.Errorf("发送过程异常（panic）: %v", rec)
			}
		}()
		return alerting.SendChannelVerbose(ctx, ch, payload, step)
	}()
	result := map[string]any{
		"channel_id":     ch.ID,
		"channel_name":   ch.Name,
		"type":           ch.Type,
		"logs":           logs,
		"rendered_title": renderedTitle,
		"rendered_body":  renderedBody,
		"points_count":   pointsCount,
		"series_key":     payload.SeriesKey,
		"chart":          chartURL,
	}
	if err != nil {
		result["ok"] = false
		// error 永不空：Error() 为空串的异常错误回退显示类型名（前端以 error 展示失败原因）。
		msg := strings.TrimSpace(err.Error())
		if msg == "" {
			msg = fmt.Sprintf("发送失败且未返回错误信息（错误类型 %T，详见下方步骤日志最后几行）", err)
		}
		result["error"] = msg
		writeJSON(w, http.StatusOK, result) // 200 返回失败详情，前端按 ok 字段判断
		s.logger.Warn("alerts: channel test failed", "channel", ch.Name, "err", err)
		// 失败同样记录测试日志（source=test，日志页可查失败历史与错误详情）
		_ = s.store.InsertNotificationLog(r.Context(), storage.NotificationLog{
			Source:      "test",
			ChannelID:   &ch.ID,
			ChannelName: ch.Name,
			ChannelType: ch.Type,
			RuleName:    "渠道测试",
			State:       "test",
			OK:          false,
			Error:       msg,
			MsgTitle:    renderedTitle, // 渲染后的发送内容（日志页点开查看）
			MsgBody:     renderedBody,
		})
		return
	}
	result["ok"] = true
	result["message"] = "测试消息发送成功"
	// 记录测试发送日志（source=test，日志页可查渠道测试历史）
	_ = s.store.InsertNotificationLog(r.Context(), storage.NotificationLog{
		Source:      "test",
		ChannelID:   &ch.ID,
		ChannelName: ch.Name,
		ChannelType: ch.Type,
		RuleName:    "渠道测试",
		State:       "test",
		OK:          true,
		MsgTitle:    renderedTitle,
		MsgBody:     renderedBody,
	})
	writeJSON(w, http.StatusOK, result)
}

// chartDataURL 以告警载荷现渲图表 PNG 并转 data URL（测试弹窗回显，与邮件内嵌图同源）。
func chartDataURL(payload *domain.AlertPayload) string {
	if len(payload.Points) < 2 {
		return ""
	}
	pngBytes := alerting.BuildAlertPNG(payload, 600, 240)
	if len(pngBytes) == 0 {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngBytes)
}

// pickTestSeries 渠道测试的展示序列选择：优先流量/利用率类指标（曲线有变化，
// 附图观感真实），跳过恒值开关量（如 ifOperStatus 恒 1 呈平线）；无首选时取
// 最新更新的非 status/uptime 数值序列，兜底任一数值序列。
func pickTestSeries(cvs []storage.CurrentValue) *storage.CurrentValue {
	var numeric []storage.CurrentValue
	for _, cv := range cvs {
		if cv.Value != nil {
			numeric = append(numeric, cv)
		}
	}
	if len(numeric) == 0 {
		return nil
	}
	preferred := []string{"ifHCInOctets", "ifHCOutOctets", "ifInUtilPct", "ifOutUtilPct", "ifInErrors", "ifOutErrors", "cpu", "mem"}
	for _, name := range preferred {
		for i := range numeric {
			if strings.Contains(strings.ToLower(numeric[i].SeriesKey), strings.ToLower(name)) {
				return &numeric[i]
			}
		}
	}
	for i := range numeric {
		lo := strings.ToLower(numeric[i].SeriesKey)
		if !strings.Contains(lo, "status") && !strings.Contains(lo, "uptime") {
			return &numeric[i]
		}
	}
	return &numeric[0]
}

// handleListNotificationLogs 返回通知发送日志（告警/报表/测试统一查看，
// 支持 source=alert|report、ok=true|false、since=unix秒、limit（≤1000）过滤）。
func (s *Server) handleListNotificationLogs(w http.ResponseWriter, r *http.Request) {
	source := r.URL.Query().Get("source")
	limit := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 1000 {
		limit = v
	}
	var since time.Time
	if v, err := strconv.ParseInt(r.URL.Query().Get("since"), 10, 64); err == nil {
		since = time.Unix(v, 0)
	}
	var ok *bool
	if r.URL.Query().Has("ok") {
		v := r.URL.Query().Get("ok") == "true"
		ok = &v
	}
	logs, err := s.store.ListNotificationLogs(r.Context(), source, ok, since, limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list notification logs failed")
		return
	}
	if logs == nil {
		logs = []storage.NotificationLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

// handleListMaintenances 返回全部静默窗口（未过期在前）。
func (s *Server) handleListMaintenances(w http.ResponseWriter, r *http.Request) {
	items, err := s.store.ListAlertMaintenances(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list maintenances failed")
		return
	}
	if items == nil {
		items = []domain.AlertMaintenance{}
	}
	writeJSON(w, http.StatusOK, items)
}

// handleCreateMaintenance 创建静默窗口（设备/规则维度，窗口期内通知被抑制、事件照常记录）。
// scope_name 由服务端按对象查询补全，不信任客户端。
// 循环排程（F-4）：repeat_mode 支持 daily/weekly（按 start_at 的时钟时刻周期开窗，
// 时长 end_at-start_at）；repeat_until 非空时循环在该时刻后停止。
func (s *Server) handleCreateMaintenance(w http.ResponseWriter, r *http.Request) {
	var p struct {
		ScopeType   string     `json:"scope_type"`
		ScopeID     int64      `json:"scope_id"`
		StartAt     time.Time  `json:"start_at"`
		EndAt       time.Time  `json:"end_at"`
		RepeatMode  string     `json:"repeat_mode"`
		RepeatUntil *time.Time `json:"repeat_until"`
		Note        string     `json:"note"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.ScopeType != domain.MaintScopeDevice && p.ScopeType != domain.MaintScopeRule {
		writeError(w, http.StatusBadRequest, "scope_type must be device or rule")
		return
	}
	if p.ScopeID <= 0 {
		writeError(w, http.StatusBadRequest, "scope_id is required")
		return
	}
	if !p.EndAt.After(p.StartAt) {
		writeError(w, http.StatusBadRequest, "end_at must be after start_at")
		return
	}
	// 一次性窗口要求结束时间在未来；循环窗口的 start/end 只是首个窗口模板
	//（如「昨天 09:00~11:00、每天重复」= 此后每天 9-11 点静默），允许位于过去。
	if p.RepeatMode == "" && p.EndAt.Before(time.Now()) {
		writeError(w, http.StatusBadRequest, "end_at must be in the future")
		return
	}
	switch p.RepeatMode {
	case domain.MaintRepeatNone, domain.MaintRepeatDaily, domain.MaintRepeatWeekly:
		// 合法模式
	default:
		writeError(w, http.StatusBadRequest, "repeat_mode must be empty, daily or weekly")
		return
	}
	if p.RepeatUntil != nil && p.RepeatMode == domain.MaintRepeatNone {
		writeError(w, http.StatusBadRequest, "repeat_until requires repeat_mode")
		return
	}
	// 查对象名（冗余存储用于展示，避免后续改名导致列表失联）。
	name := ""
	switch p.ScopeType {
	case domain.MaintScopeDevice:
		dev, err := s.store.GetDevice(r.Context(), p.ScopeID)
		if err != nil {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		name = dev.Name
	case domain.MaintScopeRule:
		rules, err := s.store.ListAlertRules(r.Context())
		if err != nil {
			writeError(w, http.StatusInternalServerError, "list alert rules failed")
			return
		}
		for _, ru := range rules {
			if ru.ID == p.ScopeID {
				name = ru.Name
				break
			}
		}
		if name == "" {
			writeError(w, http.StatusNotFound, "alert rule not found")
			return
		}
	}
	if p.StartAt.IsZero() {
		p.StartAt = time.Now()
	}
	m := domain.AlertMaintenance{
		ScopeType:   p.ScopeType,
		ScopeID:     p.ScopeID,
		ScopeName:   name,
		StartAt:     p.StartAt,
		EndAt:       p.EndAt,
		RepeatMode:  p.RepeatMode,
		RepeatUntil: p.RepeatUntil,
		Note:        p.Note,
		CreatedBy:   s.currentUsername(r),
	}
	id, createdAt, err := s.store.CreateAlertMaintenance(r.Context(), m)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create maintenance failed")
		return
	}
	m.ID = id
	m.CreatedAt = createdAt
	s.store.LogOperation(r.Context(), m.CreatedBy, "alert.maintenance.create", p.ScopeType,
		strconv.FormatInt(p.ScopeID, 10),
		fmt.Sprintf("%s → %s: %s", p.StartAt.Format(time.RFC3339), p.EndAt.Format(time.RFC3339), p.Note),
		r.RemoteAddr)
	writeJSON(w, http.StatusCreated, m)
}

// handleDeleteMaintenance 删除静默窗口。
func (s *Server) handleDeleteMaintenance(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid maintenance id")
		return
	}
	err = s.store.DeleteAlertMaintenance(r.Context(), id)
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "maintenance not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "delete maintenance failed")
	default:
		s.store.LogOperation(r.Context(), s.currentUsername(r), "alert.maintenance.delete",
			"maintenance", strconv.FormatInt(id, 10), "", r.RemoteAddr)
		writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
	}
}
