package server

// handlers_report.go：设备图表报表推送（独立功能）。
// 预览：按设备+时间窗+可选 series 拉取真实数据点（前端画图预览）。
// 发送：将图形（邮件内嵌 SVG+数据表）与最新数据经所选渠道发出。

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/alerting"
	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

// reportSeries 报表单序列数据（预览与发送共用结构）。
type reportSeries struct {
	Key      string              `json:"key"`
	Instance string              `json:"instance"`
	Latest   *float64            `json:"latest"`
	Points   []domain.AlertPoint `json:"points"`
}

// reportWindow 解析时间窗参数（默认 1h，上限 7d）。
func reportWindow(ws string) time.Duration {
	win := time.Hour
	if d, err := time.ParseDuration(ws); err == nil && d > 0 {
		win = d
	}
	if win > 7*24*time.Hour {
		win = 7 * 24 * time.Hour
	}
	return win
}

// fetchReportSeries 拉取设备指定序列（缺省=最新有值序列）在时间窗内的数据点。
// 接收 ctx 而非 *http.Request：HTTP handler 与报表定时调度器（后台任务）共用。
func (s *Server) fetchReportSeries(ctx context.Context, deviceID int64, keys []string, win time.Duration) ([]reportSeries, error) {
	if len(keys) == 0 {
		// 未指定序列：取设备全部有值序列（上限 8，覆盖上/下行等多指标）。
		cvs, err := s.store.ListCurrentValues(ctx, deviceID)
		if err != nil {
			return nil, err
		}
		for i := range cvs {
			if cvs[i].Value != nil {
				keys = append(keys, cvs[i].SeriesKey)
			}
			if len(keys) >= 64 {
				break
			}
		}
		if len(keys) == 0 {
			return nil, fmt.Errorf("设备暂无数值型实时值，无法生成报表")
		}
	}
	now := time.Now()
	from := now.Add(-win)
	batch, err := s.tsdb.QueryBatch(ctx, keys, from, now, 120)
	if err != nil {
		return nil, err
	}
	// 实例名取标签（series_key 尾段是 ifIndex/MAC，对用户不友好）
	cvMap := map[string]*storage.CurrentValue{}
	if cvs, err := s.store.ListCurrentValues(ctx, deviceID); err == nil {
		for i := range cvs {
			cvMap[cvs[i].SeriesKey] = &cvs[i]
		}
	}
	out := make([]reportSeries, 0, len(keys))
	for _, k := range keys {
		rs := reportSeries{Key: k, Instance: k}
		if cv := cvMap[k]; cv != nil {
			if name := instanceLabel(*cv, ""); name != "" {
				rs.Instance = name
			}
		}
		for _, p := range batch[k] {
			if !p.Valid {
				continue
			}
			rs.Points = append(rs.Points, domain.AlertPoint{TS: p.TS.Unix(), V: p.Value})
		}
		if n := len(rs.Points); n > 0 {
			v := rs.Points[n-1].V
			rs.Latest = &v
		}
		out = append(out, rs)
	}
	return out, nil
}

// handleDeviceReportPreview GET /api/devices/{id}/report/preview?window=1h&series=k1&series=k2
func (s *Server) handleDeviceReportPreview(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid device id"})
		return
	}
	win := reportWindow(r.URL.Query().Get("window"))
	series, err := s.fetchReportSeries(r.Context(), id, r.URL.Query()["series"], win)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"window": win.String(),
		"series": series,
	})
}

// ReportSeriesMeta 模板卡序列元数据（发送时前端随清单传入）。
type ReportSeriesMeta struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Color  string `json:"color"`
	Smooth bool   `json:"smooth"`
}

// deviceReportBuild 单设备报表构建产物（面板/统计/序列数）。
type deviceReportBuild struct {
	Panels        []alerting.MultiPanel
	StatsRows     [][]string
	StatsLines    []string
	SeriesN       int
	FirstKey      string
	FirstInstance string
	FirstLatest   *float64
}

// reportChannelMap 渠道 ID → 渠道（发送前统一拉取）。
func (s *Server) reportChannelMap(ctx context.Context) (map[int64]domain.AlertChannel, error) {
	chs, err := s.store.ListAlertChannels(ctx)
	if err != nil {
		return nil, err
	}
	m := make(map[int64]domain.AlertChannel, len(chs))
	for _, c := range chs {
		m[c.ID] = c
	}
	return m, nil
}

// buildDeviceReport 拉取单设备序列并构建面板与统计（同实例多指标合并为一个面板多条线）。
// titlePrefix 非空时面板标题/统计实例名加前缀（多设备合并邮件中区分归属）。
func (s *Server) buildDeviceReport(ctx context.Context, dev *domain.Device, keys []string, metas []ReportSeriesMeta, win time.Duration, titlePrefix string) (*deviceReportBuild, error) {
	// 模板卡元数据：key → {label, color, smooth}（图例/统计/平滑样式对齐设备面板）。
	metaOf := map[string]ReportSeriesMeta{}
	for _, m := range metas {
		metaOf[m.Key] = m
	}
	series, err := s.fetchReportSeries(ctx, dev.ID, keys, win)
	if err != nil {
		return nil, err
	}
	out := &deviceReportBuild{SeriesN: len(series)}
	if len(series) > 0 {
		out.FirstKey, out.FirstInstance, out.FirstLatest = series[0].Key, series[0].Instance, series[0].Latest
	}
	symbolOf := func(key string) string {
		if i := strings.LastIndex(key, "/"); i >= 0 {
			if j := strings.LastIndex(key[:i], "/"); j >= 0 {
				return key[j+1 : i]
			}
		}
		return key
	}
	labelOfKey := func(key string) string {
		if m, ok := metaOf[key]; ok && m.Label != "" {
			return m.Label
		}
		return symbolOf(key)
	}
	smoothOf := func(key string) bool {
		m, ok := metaOf[key]
		return ok && m.Smooth
	}
	colorOf := func(key string) string {
		if m, ok := metaOf[key]; ok {
			return m.Color
		}
		return ""
	}
	// 按实例分组：同一实例的多个 series（如下行/上行）合为一个面板多条线。
	type instGroup struct {
		unit  string
		lines []alerting.PanelLine
	}
	groups := map[string]*instGroup{}
	var instOrder []string
	for _, rs := range series {
		if len(rs.Points) == 0 {
			continue
		}
		pts := make([]alerting.Point, 0, len(rs.Points))
		for _, pt := range rs.Points {
			pts = append(pts, alerting.Point{TS: pt.TS, V: pt.V})
		}
		g, ok := groups[rs.Instance]
		if !ok {
			g = &instGroup{unit: unitOfSymbol(symbolOf(rs.Key))}
			groups[rs.Instance] = g
			instOrder = append(instOrder, rs.Instance)
		}
		if g.unit == "" {
			g.unit = unitOfSymbol(symbolOf(rs.Key))
		}
		g.lines = append(g.lines, alerting.PanelLine{
			Key:    rs.Key,
			Label:  labelOfKey(rs.Key),
			Color:  colorOf(rs.Key),
			Smooth: smoothOf(rs.Key),
			Points: pts,
		})
	}
	for _, inst := range instOrder {
		g := groups[inst]
		instLabel := inst
		if titlePrefix != "" {
			instLabel = titlePrefix + " · " + inst
		}
		out.Panels = append(out.Panels, alerting.MultiPanel{Title: instLabel, Unit: g.unit, Lines: g.lines})
		// 统计值（时间段内 min/avg/max/last，带单位）：IM 用文字行，邮件用表格行
		for _, ln := range g.lines {
			if len(ln.Points) == 0 {
				continue
			}
			var sum, mn, mx float64
			mn, mx = 1e18, -1e18
			for _, pt := range ln.Points {
				sum += pt.V
				if pt.V < mn {
					mn = pt.V
				}
				if pt.V > mx {
					mx = pt.V
				}
			}
			avg := sum / float64(len(ln.Points))
			last := ln.Points[len(ln.Points)-1].V
			out.StatsLines = append(out.StatsLines, fmt.Sprintf("%s · %s：当前 %s｜平均 %s｜最大 %s｜最小 %s",
				instLabel, labelOfKey(ln.Key),
				alerting.CompactUnit(last, g.unit), alerting.CompactUnit(avg, g.unit),
				alerting.CompactUnit(mx, g.unit), alerting.CompactUnit(mn, g.unit)))
			out.StatsRows = append(out.StatsRows, []string{
				instLabel, labelOfKey(ln.Key),
				alerting.CompactUnit(last, g.unit), alerting.CompactUnit(avg, g.unit),
				alerting.CompactUnit(mx, g.unit), alerting.CompactUnit(mn, g.unit),
			})
		}
	}
	return out, nil
}

// assembleReportPayload 组装报表载荷公共部分。
// IM/webhook 文本（Summary）：备注 + 统计值文字，供 JSON 消费方使用；
// 邮件正文（MessageBody）：备注 + 统计时间段描述——统计值由 SummaryRows 富文本
// 表格承载，不再重复「时间段统计」文字块。MessageBody 恒非空（备注为空时仅时间
// 段），避免 renderMessage 回退到含统计文字的 Summary 导致邮件图文重复。
func assembleReportPayload(note string, win time.Duration, statsLines []string, statsRows [][]string) domain.AlertPayload {
	payload := domain.AlertPayload{
		RuleName:  "图表报表",
		Severity:  domain.AlertSeverityInfo,
		State:     domain.AlertStateFiring,
		GroupName: "report",
		Timestamp: time.Now(),
	}
	summary := note
	if len(statsLines) > 0 {
		summary += "\n\n—— 时间段统计 ——\n" + strings.Join(statsLines, "\n")
	}
	payload.Summary = summary
	now := time.Now()
	period := fmt.Sprintf("统计时间段：%s（%s ~ %s）", reportWindowLabel(win),
		now.Add(-win).Format("01-02 15:04"), now.Format("15:04"))
	bodyText := strings.TrimSpace(note)
	if bodyText != "" {
		bodyText += "\n\n"
	}
	payload.MessageBody = bodyText + period
	payload.SummaryRows = statsRows
	return payload
}

// dispatchReport 经所选渠道发送并记录通知/报表日志，返回逐渠道结果与成功数。
func (s *Server) dispatchReport(ctx context.Context, payload *domain.AlertPayload, chByID map[int64]domain.AlertChannel,
	firstDevID int64, devNames string, channelIDs []int64, win time.Duration, graphN int) ([]map[string]any, int) {
	results := make([]map[string]any, 0, len(channelIDs))
	okCount := 0
	chNames := make([]string, 0, len(channelIDs))
	var firstErr string
	for _, cid := range channelIDs {
		ch, ok := chByID[cid]
		if !ok {
			results = append(results, map[string]any{"channel_id": cid, "ok": false, "error": "渠道不存在"})
			continue
		}
		chNames = append(chNames, ch.Name)
		err := alerting.SendChannel(ctx, ch, *payload)
		item := map[string]any{"channel_id": cid, "channel_name": ch.Name, "type": ch.Type, "ok": err == nil}
		if err != nil {
			item["error"] = err.Error()
			if firstErr == "" {
				firstErr = err.Error()
			}
		} else {
			okCount++
		}
		results = append(results, item)
		// 记录通知发送日志（source=report，日志页统一查看）
		errMsg := ""
		if err != nil {
			errMsg = err.Error()
		}
		_ = s.store.InsertNotificationLog(ctx, storage.NotificationLog{
			Source:      "report",
			ChannelID:   &cid,
			ChannelName: ch.Name,
			ChannelType: ch.Type,
			RuleName:    "报表发送",
			DeviceID:    &firstDevID,
			DeviceName:  devNames,
			State:       "report",
			OK:          err == nil,
			Error:       errMsg,
			MsgTitle:    payload.MessageTitle, // 发送内容（日志页点开查看）
			MsgBody:     payload.MessageBody,
		})
	}
	// 发送记录（报表页日志展示）
	_ = s.store.InsertReportLog(ctx, storage.ReportLog{
		DeviceID: firstDevID, DeviceName: devNames, Window: reportWindowLabel(win),
		GraphCount: graphN, Channels: strings.Join(chNames, ", "),
		SentCount: okCount, OK: okCount > 0, Error: firstErr,
	})
	return results, okCount
}

// handleDeviceReportSend POST /api/devices/{id}/report
// body: {window, series_keys[], series_meta[], channel_ids[], note}
// 单设备报表（设备详情「推送报表」入口）；报表页多设备合并发送走 POST /api/report/send。
func (s *Server) handleDeviceReportSend(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid device id"})
		return
	}
	var p struct {
		Window     string             `json:"window"`
		SeriesKeys []string           `json:"series_keys"`
		SeriesMeta []ReportSeriesMeta `json:"series_meta"` // 模板卡配置：label/color/smooth
		ChannelIDs []int64            `json:"channel_ids"`
		Note       string             `json:"note"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(p.ChannelIDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请至少选择一个发送渠道"})
		return
	}
	chByID, err := s.reportChannelMap(r.Context())
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	dev, err := s.store.GetDevice(r.Context(), id)
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "设备不存在"})
		return
	}
	win := reportWindow(p.Window)
	build, err := s.buildDeviceReport(r.Context(), &dev, p.SeriesKeys, p.SeriesMeta, win, "")
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": err.Error(), "results": []any{}})
		return
	}
	payload := assembleReportPayload(p.Note, win, build.StatsLines, build.StatsRows)
	payload.DeviceName = dev.Name
	payload.DeviceHost = dev.Host
	payload.DeviceID = dev.ID
	// 不设 GraphURL：报表邮件已内嵌完整图形，「在线查看图表」链接是告警邮件专用（告警正文无图需引导在线查看）
	payload.MessageTitle = fmt.Sprintf("【报表】%s 图表数据（近 %s）", dev.Name, reportWindowLabel(win))
	payload.SeriesKey = build.FirstKey
	payload.Instance = build.FirstInstance
	payload.Value = build.FirstLatest
	// 邮件附图：全部实例合并为一张多面板 PNG（上下堆叠，同实例上下行同面板多线）。
	// SVG 内嵌图邮件客户端不渲染（Gmail/Outlook/163/QQ 剥离），统一 PNG（Zabbix/Grafana 同）。
	if pngBytes := alerting.BuildMultiPNG(build.Panels, 760, 240,
		fmt.Sprintf("设备 %s · %s · %d 序列", dev.Name, reportWindowLabel(win), build.SeriesN)); len(pngBytes) > 0 {
		payload.PrebuiltChart = pngBytes
	}
	results, okCount := s.dispatchReport(r.Context(), &payload, chByID, dev.ID, dev.Name, p.ChannelIDs, win, build.SeriesN)
	writeJSON(w, http.StatusOK, map[string]any{"ok": okCount > 0, "sent": okCount, "graphs": build.SeriesN, "results": results})
}

// reportDeviceSpec 报表发送的单设备序列规格（手动发送 body 与定时报表 devices 列同构）。
type reportDeviceSpec struct {
	DeviceID   int64
	SeriesKeys []string
	SeriesMeta []ReportSeriesMeta
}

// executeMultiReport 多设备合并报表的构建与发送（POST /api/report/send 与定时报表调度器共用）。
// 返回逐渠道结果、成功数、图形数；errMsg 非空表示整体失败（无设备数据/全部设备无数据点）。
func (s *Server) executeMultiReport(ctx context.Context, win time.Duration, specs []reportDeviceSpec,
	channelIDs []int64, note string) (results []map[string]any, okCount, graphN int, errMsg string) {
	chByID, err := s.reportChannelMap(ctx)
	if err != nil {
		return nil, 0, 0, err.Error()
	}
	multi := len(specs) > 1
	var panels []alerting.MultiPanel
	var allRows [][]string
	var allLines []string
	devIDs := make([]int64, 0, len(specs))
	var devNames, skipped []string
	for _, d := range specs {
		dev, err := s.store.GetDevice(ctx, d.DeviceID)
		if err != nil {
			skipped = append(skipped, "设备已删除，请编辑对应报表清单移除该设备")
			continue
		}
		prefix := ""
		if multi {
			prefix = dev.Name
		}
		build, err := s.buildDeviceReport(ctx, &dev, d.SeriesKeys, d.SeriesMeta, win, prefix)
		if err != nil {
			skipped = append(skipped, dev.Name)
			continue
		}
		devIDs = append(devIDs, dev.ID)
		devNames = append(devNames, dev.Name)
		panels = append(panels, build.Panels...)
		allRows = append(allRows, build.StatsRows...)
		allLines = append(allLines, build.StatsLines...)
		graphN += build.SeriesN
	}
	if len(panels) == 0 {
		msg := "所选图形均无数据点"
		if len(skipped) > 0 {
			msg = "获取数据失败：" + strings.Join(skipped, "、")
		}
		return nil, 0, 0, msg
	}
	title := fmt.Sprintf("【报表】%s 图表数据（近 %s）", strings.Join(devNames, "、"), reportWindowLabel(win))
	if multi {
		title = fmt.Sprintf("【报表】%d 台设备图表数据（近 %s）", len(devNames), reportWindowLabel(win))
	}
	payload := assembleReportPayload(note, win, allLines, allRows)
	payload.DeviceName = strings.Join(devNames, ", ")
	payload.MessageTitle = title
	// 邮件附图：全部设备的实例面板合并为一张多面板 PNG。
	footer := fmt.Sprintf("%d 台设备 · 近 %s · %d 序列", len(devNames), reportWindowLabel(win), graphN)
	if multi {
		footer = strings.Join(devNames, "、") + " · " + footer
	}
	if pngBytes := alerting.BuildMultiPNG(panels, 760, 240, footer); len(pngBytes) > 0 {
		payload.PrebuiltChart = pngBytes
	}
	results, okCount = s.dispatchReport(ctx, &payload, chByID, devIDs[0], strings.Join(devNames, ", "), channelIDs, win, graphN)
	return results, okCount, graphN, ""
}

// handleReportSend POST /api/report/send
// body: {window, devices:[{device_id, series_keys[], series_meta[]}], channel_ids[], note}
// 报表页多设备合并发送：所有设备的面板合并进同一封邮件（一张多面板 SVG + 一张统计表）。
func (s *Server) handleReportSend(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Window  string `json:"window"`
		Devices []struct {
			DeviceID   int64              `json:"device_id"`
			SeriesKeys []string           `json:"series_keys"`
			SeriesMeta []ReportSeriesMeta `json:"series_meta"`
		} `json:"devices"`
		ChannelIDs []int64 `json:"channel_ids"`
		Note       string  `json:"note"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
		return
	}
	if len(p.Devices) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请至少添加一个设备的图形"})
		return
	}
	if len(p.ChannelIDs) == 0 {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请至少选择一个发送渠道"})
		return
	}
	specs := make([]reportDeviceSpec, 0, len(p.Devices))
	for _, d := range p.Devices {
		specs = append(specs, reportDeviceSpec{DeviceID: d.DeviceID, SeriesKeys: d.SeriesKeys, SeriesMeta: d.SeriesMeta})
	}
	results, okCount, graphN, errMsg := s.executeMultiReport(r.Context(), reportWindow(p.Window), specs, p.ChannelIDs, p.Note)
	if errMsg != "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": errMsg, "results": []any{}})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": okCount > 0, "sent": okCount, "graphs": graphN, "results": results})
}

// handleListReportLogs GET /api/report/logs
func (s *Server) handleListReportLogs(w http.ResponseWriter, r *http.Request) {
	logs, err := s.store.ListReportLogs(r.Context(), 50)
	if err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": err.Error()})
		return
	}
	// 空表时 storage 返回 nil slice：JSON 会编成 null 而非 []，
	// 前端 sendLogs.length 直接炸（对齐其余 List handler 的空清单守卫）。
	if logs == nil {
		logs = []storage.ReportLog{}
	}
	writeJSON(w, http.StatusOK, logs)
}

// unitOfSymbol 指标单位推断（Octets 速率→bps、利用率→%、包→pps）。
func unitOfSymbol(symbol string) string {
	switch {
	case containsAny(symbol, "Octets", "Bits"):
		return "bps"
	case containsAny(symbol, "Util"):
		return "%"
	case containsAny(symbol, "Packets", "Pkts", "Errors", "Discards"):
		return "pps"
	}
	return ""
}

func containsAny(s string, subs ...string) bool {
	for _, sub := range subs {
		if strings.Contains(s, sub) {
			return true
		}
	}
	return false
}

// reportWindowLabel 时间窗人性化标签。
func reportWindowLabel(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d天", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d小时", int(d.Hours()))
	default:
		return fmt.Sprintf("%d分钟", int(d.Minutes()))
	}
}
