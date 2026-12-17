package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
	"go-mon/internal/template"
)

// maxCardSeriesKeys 限制单张 chart 卡逐实例渲染的 series 数，
// 防止超大 LLD 表（如上千无线客户端）把页面打爆。
// 设为 0 表示不限制（设备接口数通常不超过几十个）。
const maxCardSeriesKeys = 0

// maxCardSparkKeys 限制 stat 卡迷你趋势的数据源 series 数。
const maxCardSparkKeys = 4

// deviceCardsView 是设备列表/详情页的卡片视图。
type deviceCardsView struct {
	DeviceID   int64               `json:"device_id"`
	Name       string              `json:"name"`
	Host       string              `json:"host"`
	Port       int                 `json:"port"`
	Kind       string              `json:"kind,omitempty"` // snmp | host（主机自监控）
	Status     domain.DeviceStatus `json:"status"`
	GroupName  string              `json:"group_name"`
	LastSeen   *time.Time          `json:"last_seen"`
	LastError  string              `json:"last_error"`
	Cards      []domain.CardView   `json:"cards"`
	CardLayout json.RawMessage     `json:"card_layout,omitempty"` // 设备级卡片布局（拖拽编辑持久化）
}

// handleDevicesCards 返回全部设备的卡片视图（设备列表页单次请求渲染）。
func (s *Server) handleDevicesCards(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list devices failed")
		return
	}
	out := make([]deviceCardsView, 0, len(devices))
	for _, d := range devices {
		out = append(out, s.buildDeviceCardsView(r.Context(), d))
	}
	writeJSON(w, http.StatusOK, out)
}

// handleDeviceCards 返回单台设备的卡片视图（详情页 chart 卡渲染）。
func (s *Server) handleDeviceCards(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	device, err := s.store.GetDevice(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load device failed")
		return
	}
	view := s.buildDeviceCardsView(r.Context(), device)
	// 附带设备级卡片布局（前端拖拽编辑持久化；无布局时为空数组）。
	layout, err := s.store.GetCardLayout(r.Context(), id)
	if err == nil && len(layout) > 0 {
		view.CardLayout = json.RawMessage(layout)
	} else if view.CardLayout == nil {
		view.CardLayout = json.RawMessage("[]")
	}
	writeJSON(w, http.StatusOK, view)
}

// handleGetCardLayout 返回设备卡片布局 JSONB。
func (s *Server) handleGetCardLayout(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	layout, err := s.store.GetCardLayout(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load layout failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(layout)
}

// handleSaveCardLayout 保存设备卡片布局 JSONB（前端拖拽编辑后回传）。
func (s *Server) handleSaveCardLayout(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body failed")
		return
	}
	if err := s.store.SaveCardLayout(r.Context(), id, body); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleGetDefaultCardLayout 返回设备的默认卡片布局快照；未设置时返回 200 + JSON null
// （而非 404）：「从未存过默认布局」是已知正常状态，404 会让浏览器控制台持续报红、
// 造成故障假象；前端拿到 null 回退出厂默认。
func (s *Server) handleGetDefaultCardLayout(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	layout, err := s.store.GetDefaultCardLayout(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte("null"))
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "load default layout failed")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(layout)
}

// handleSaveDefaultCardLayout 把当前布局快照为设备默认布局（「存为默认」）。
func (s *Server) handleSaveDefaultCardLayout(w http.ResponseWriter, r *http.Request) {
	id, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, http.StatusBadRequest, "read body failed")
		return
	}
	if err := s.store.SaveDefaultCardLayout(r.Context(), id, body); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// buildDeviceCardsView 组装单设备的卡片。
// 卡片来源优先级：设备挂载的卡片模板 > 采集模板内嵌 cards。
func (s *Server) buildDeviceCardsView(ctx context.Context, device domain.Device) deviceCardsView {
	view := deviceCardsView{
		DeviceID:  device.ID,
		Name:      device.Name,
		Host:      device.Host,
		Port:      device.Port,
		Kind:      device.Kind,
		Status:    device.Status,
		GroupName: device.GroupName,
		LastSeen:  device.LastSeen,
		LastError: device.LastError,
		Cards:     []domain.CardView{},
	}

	// 卡片来源按优先级合并（同名同类型先到者得，同名不同类型允许共存）：
	// 卡片模板 cards > 采集模板内嵌 cards。
	seen := map[string]bool{}
	var cards []domain.CardDef
	addCards := func(defs []domain.CardDef) {
		for _, c := range defs {
			nt := c.Name + "\x00" + c.Type
			if seen[nt] {
				continue
			}
			seen[nt] = true
			cards = append(cards, c)
		}
	}

	var templates []domain.Template
	if device.CardTemplateID != nil {
		ct, err := s.store.GetCardTemplate(ctx, *device.CardTemplateID)
		if err != nil {
			slog.Warn("cards: load card template failed", "device", device.ID, "card_template", *device.CardTemplateID, "err", err)
		} else {
			addCards(ct.Cards)
			templates, err = s.store.GetTemplatesByIDs(ctx, unionIDs(device.TemplateIDs, ct.TemplateIDs))
			if err != nil {
				slog.Warn("cards: load referenced templates failed", "device", device.ID, "err", err)
				return view
			}
		}
	}
	if templates == nil {
		var err error
		templates, err = s.store.GetTemplatesByIDs(ctx, device.TemplateIDs)
		if err != nil {
			return view
		}
	}
	labelTmpl := collectDeviceCards(templates)
	addCards(labelTmpl.cards)
	if len(cards) == 0 {
		return view
	}

	currentValues, err := s.store.ListCurrentValues(ctx, device.ID)
	if err != nil {
		slog.Warn("cards: list current values failed", "device", device.ID, "err", err)
		return view
	}
	// 发现快照按组分桶：table 卡行源需要「发现列定义的实例」全集
	//（含组内无数值指标的实例，如只配 apName 的 AP 表）。
	instancesByGroup := map[string][]domain.Instance{}
	if allInstances, err := s.store.ListInstances(ctx, device.ID); err == nil {
		for _, gi := range allInstances {
			instancesByGroup[gi.Group] = append(instancesByGroup[gi.Group], gi)
		}
	}
	view.Cards = buildCardViews(currentValues, cards, labelTmpl, instancesByGroup)
	return view
}

// deviceCardSources 是设备挂载模板中与卡片渲染相关的配置集合。
type deviceCardSources struct {
	cards         []domain.CardDef
	cardLabels    map[string]string // card name → 来源模板的 instance_label（各卡独立）
	instanceLabel string            // 兼容字段：首个非空模板的 instance_label（旧调用方）
}

// collectDeviceCards 解析设备全部模板的 cards 定义与实例标签模板。
// 同名卡片先挂载者优先；每张卡携带其来源模板的 instance_label，
// 渲染时各卡用自己的标签模板（多 LLD 组场景下 {WlanStaIP}/{ifname} 等互不覆盖）。
func collectDeviceCards(templates []domain.Template) deviceCardSources {
	var out deviceCardSources
	out.cardLabels = map[string]string{}
	// 去重 key = name+type：同名不同类型允许共存（如"流量" chart + table），
	// 同名同类型先挂载者保留（模板继承链内覆盖场景）。
	seen := map[string]bool{}
	for _, tpl := range templates {
		f, err := template.Parse(tpl.Yaml)
		if err != nil {
			continue
		}
		if out.instanceLabel == "" && f.InstanceLabel != "" {
			out.instanceLabel = f.InstanceLabel
		}
		for _, c := range f.Cards {
			nt := c.Name + "\x00" + c.Type
			if seen[nt] {
				continue
			}
			seen[nt] = true
			out.cards = append(out.cards, c)
			out.cardLabels[c.Name] = f.InstanceLabel
		}
	}
	return out
}

// buildCardViews 将 cards 定义结合设备实时值组装为可渲染视图。
// 卡片模板的 series 允许 group 为空：此时按 symbol 匹配设备任意采集组的指标。
// sources.cardLabels 提供每张卡各自的实例标签模板（多 LLD 组场景各卡隔离），
// 缺失时回退 sources.instanceLabel（首个非空模板，兼容单组监控）。
// instancesByGroup 提供各采集组的发现快照（group → 实例），table 卡行源合并用：
// LLD 语义中「发现列定义实例存在性」，组内无数值指标的实例（如纯名称列）也应成行。
func buildCardViews(currentValues []storage.CurrentValue, cards []domain.CardDef, sources deviceCardSources, instancesByGroup map[string][]domain.Instance) []domain.CardView {
	bySymbol := map[string][]storage.CurrentValue{}     // "group/symbol" 索引
	bySymbolOnly := map[string][]storage.CurrentValue{} // "symbol" 索引（跨组）
	for _, cv := range currentValues {
		group, symbol, _ := parseSeriesKey(cv.SeriesKey)
		bySymbol[group+"/"+symbol] = append(bySymbol[group+"/"+symbol], cv)
		bySymbolOnly[symbol] = append(bySymbolOnly[symbol], cv)
	}
	for k := range bySymbol {
		sort.Slice(bySymbol[k], func(i, j int) bool {
			return bySymbol[k][i].SeriesKey < bySymbol[k][j].SeriesKey
		})
	}
	for k := range bySymbolOnly {
		sort.Slice(bySymbolOnly[k], func(i, j int) bool {
			return bySymbolOnly[k][i].SeriesKey < bySymbolOnly[k][j].SeriesKey
		})
	}
	lookup := func(group, symbol string) []storage.CurrentValue {
		if group != "" {
			return bySymbol[group+"/"+symbol]
		}
		return bySymbolOnly[symbol]
	}
	// labelOf 取某卡的实例标签模板：优先 cardLabels[cardName]，回退全局 instanceLabel。
	labelOf := func(cardName string) string {
		if t, ok := sources.cardLabels[cardName]; ok && t != "" {
			return t
		}
		return sources.instanceLabel
	}

	views := make([]domain.CardView, 0, len(cards))
	for _, c := range cards {
		view := domain.CardView{Name: c.Name, Type: c.Type, Mode: c.Mode, Days: c.Days, Weight: c.Weight}
		labelTmpl := labelOf(c.Name)
		switch c.Type {
		case domain.CardTypeStat:
			for _, s := range c.Series {
				entry := lookup(s.Group, s.Symbol)
				item := domain.CardItemView{Label: s.Label, Icon: s.Icon, Unit: s.Unit, Format: s.Format}
				if len(entry) > 0 {
					item.Value = aggregateValues(s.AggOr(domain.CardAggSum), entry)
					item.TextValue = entry[0].TextValue
					for i := 0; i < len(entry) && i < maxCardSparkKeys; i++ {
						item.SparkKeys = append(item.SparkKeys, entry[i].SeriesKey)
					}
				}
				view.Items = append(view.Items, item)
			}
		case domain.CardTypeChart:
			for _, s := range c.Series {
				entry := lookup(s.Group, s.Symbol)
				sv := domain.CardSeriesView{
					Label:  s.Label,
					Color:  s.Color,
					Unit:   s.Unit,
					Mode:   c.ModeOr(domain.CardModePerInstance),
					Smooth: s.Smooth,
					Stats:  s.Stats,
					Minmax: s.Minmax,
				}
				for i := 0; i < len(entry); i++ {
					if maxCardSeriesKeys > 0 && i >= maxCardSeriesKeys {
						break
					}
					sv.Keys = append(sv.Keys, entry[i].SeriesKey)
					sv.KeyLabels = append(sv.KeyLabels, instanceLabel(entry[i], labelTmpl))
				}
				view.Series = append(view.Series, sv)
			}
		case domain.CardTypeTable:
			var groupInstances []domain.Instance
			if c.Source != nil {
				groupInstances = instancesByGroup[c.Source.Group]
			}
			buildTableRowView(currentValues, groupInstances, c, &view)
		case domain.CardTypeRatio:
			buildRatioView(currentValues, c, &view)
		case domain.CardTypeRate:
			buildRateView(currentValues, c, &view)
		}
		views = append(views, view)
	}
	return views
}

// aggregateValues 对一组实时值执行 sum/avg/max/count/first。
func aggregateValues(agg string, entries []storage.CurrentValue) *float64 {
	if len(entries) == 0 {
		return nil
	}
	var out float64
	switch agg {
	case domain.CardAggCount:
		out = float64(len(entries))
	case domain.CardAggAvg:
		for _, e := range entries {
			if e.Value != nil {
				out += *e.Value
			}
		}
		out /= float64(len(entries))
	case domain.CardAggMax:
		for _, e := range entries {
			if e.Value != nil && *e.Value > out {
				out = *e.Value
			}
		}
	case domain.CardAggFirst:
		if entries[0].Value != nil {
			out = *entries[0].Value
		}
	default: // sum
		for _, e := range entries {
			if e.Value != nil {
				out += *e.Value
			}
		}
	}
	return &out
}

// unionIDs 取并集（保持顺序，去重）。
func unionIDs(a, b []int64) []int64 {
	seen := make(map[int64]bool, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, id := range a {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	for _, id := range b {
		if !seen[id] {
			seen[id] = true
			out = append(out, id)
		}
	}
	return out
}

// maxTableRows 限制 table 卡渲染的实例行数。
const maxTableRows = 100

// buildTableRowView 组装 table 卡：以 LLD 组的实例为行、列定义为取值规则。
// from=label 取实例宏文本；from=metric 取 (group, symbol, instance) 的实时值。
// 行源 = 数值样本实例 ∪ 发现快照实例：仅靠数值样本会把「发现列正常但组内
// 无数值指标」的实例（如只配了 apName 的 AP 表）整行丢掉。
func buildTableRowView(currentValues []storage.CurrentValue, groupInstances []domain.Instance, c domain.CardDef, view *domain.CardView) {
	if c.Source == nil || c.Source.Group == "" || len(c.Columns) == 0 {
		view.Unsupported = true
		return
	}
	// 实例集合与指标索引：instance → labels / symbol → instance → value。
	type inst struct {
		key     string
		labels  map[string]string
		metrics map[string]storage.CurrentValue
	}
	instances := map[string]*inst{}
	var order []string
	for _, cv := range currentValues {
		_, group, symbol, instance := splitSeriesKey4(cv.SeriesKey)
		if group != c.Source.Group || instance == "" {
			continue
		}
		if _, ok := instances[instance]; !ok {
			instances[instance] = &inst{key: instance, labels: cv.Labels, metrics: map[string]storage.CurrentValue{}}
			order = append(order, instance)
		}
		instances[instance].metrics[symbol] = cv
	}
	// 合并发现快照：无数值样本的实例补为行（labels 用快照）。
	// current_value 与 instances 由 UpsertInstances 保证一致，并集仅作兜底。
	for _, gi := range groupInstances {
		if _, ok := instances[gi.Key]; ok {
			continue
		}
		instances[gi.Key] = &inst{key: gi.Key, labels: gi.Labels, metrics: map[string]storage.CurrentValue{}}
		order = append(order, gi.Key)
	}
	if len(order) == 0 {
		return
	}
	sort.Strings(order)
	if len(order) > maxTableRows {
		order = order[:maxTableRows]
	}

	for _, col := range c.Columns {
		view.Columns = append(view.Columns, col.Label)
	}
	for _, ins := range order {
		row := domain.CardRowView{Key: ins}
		it := instances[ins]
		for _, col := range c.Columns {
			cell := domain.CardCellView{Unit: col.Unit}
			switch col.From {
			case "metric":
				if cv, ok := it.metrics[col.Symbol]; ok {
					cell.Value = cv.Value
					cell.TextValue = cv.TextValue
					cell.SeriesKey = cv.SeriesKey
					cell.Spark = col.Spark
					if col.Unit != "" {
						cell.Unit = col.Unit
					}
				}
			default: // label
				cell.TextValue = it.labels[col.Key]
			}
			row.Cells = append(row.Cells, cell)
		}
		view.Rows = append(view.Rows, row)
	}
}

// splitSeriesKey4 拆解 series key 并返回实例段（可能为空）。
func splitSeriesKey4(key string) (devicePart, group, symbol, instance string) {
	parts := splitKey(key)
	return parts[0], parts[1], parts[2], parts[3]
}

// splitKey 将 "d{id}/{group}/{symbol}[/{instance}]" 切为至多 4 段。
func splitKey(key string) [4]string {
	var out [4]string
	rest := key
	for i := 0; i < 4; i++ {
		idx := -1
		for j := 0; j < len(rest); j++ {
			if rest[j] == '/' {
				idx = j
				break
			}
		}
		if idx < 0 {
			out[i] = rest
			rest = ""
		} else {
			out[i] = rest[:idx]
			rest = rest[idx+1:]
		}
	}
	return out
}

// instanceLabel 从实时值生成实例展示名（Zabbix 图例风格）。
// 模板定义了 instance_label（如 "{ifname} ({ifalias})"）时按其展开；
// 未定义时默认组合：ifname (ifalias)——别名与接口名不同且非设备厂商默认描述时附带，
// 否则回退 ifname → 任意宏值 → 实例段。
func instanceLabel(cv storage.CurrentValue, labelTmpl string) string {
	_, _, instance := parseSeriesKey(cv.SeriesKey)
	if labelTmpl != "" {
		if out := renderLabelTemplate(labelTmpl, cv.Labels); out != "" {
			return out
		}
	}
	name := cv.Labels["ifname"]
	if name == "" {
		// mini_snmpd 类精简 agent 仅暴露 ifDescr（无 ifname 列），固定取 ifdescr——
		// 不能直接落入下方任意宏回退：labels 混有 ifindex/端口/阈值等宏值，map
		// 遍历无序会随机选中错误标签（如 "2"/"161"）。
		name = cv.Labels["ifdescr"]
	}
	if name == "" {
		for _, v := range cv.Labels {
			if v != "" && isDiscoveryMacro(v) {
				name = v
				break
			}
		}
	}
	if name == "" {
		return instance
	}
	// 默认组合：别名存在且与接口名不同时以 "名称 (别名)" 展示（Zabbix 常见图例形态）
	if alias := cv.Labels["ifalias"]; alias != "" && alias != name {
		return name + " (" + alias + ")"
	}
	return name
}

// renderLabelTemplate 按模板展开实例标签：{key} → labels[key]。
// 全部占位符解析为空时返回空串（调用方回退默认逻辑）。
func renderLabelTemplate(tmpl string, labels map[string]string) string {
	var b strings.Builder
	resolved := false
	for i := 0; i < len(tmpl); {
		if tmpl[i] == '{' {
			if end := strings.IndexByte(tmpl[i:], '}'); end > 0 {
				key := tmpl[i+1 : i+end]
				v := labels[key]
				if v != "" {
					resolved = true
				}
				b.WriteString(v)
				i += end + 1
				continue
			}
		}
		b.WriteByte(tmpl[i])
		i++
	}
	if !resolved {
		return "" // 没有任何占位符解析到值，回退默认标签逻辑
	}
	return strings.TrimSpace(b.String())
}

// isDiscoveryMacro 判断宏值是否看起来像发现值（跳过全局宏注入的 OID/端口等静态值）。
func isDiscoveryMacro(v string) bool {
	return !strings.HasPrefix(v, ".") && !strings.HasPrefix(v, "$")
}

// buildRatioView 组装 ratio 卡：统计满足条件的实例数 / 全部实例数。
// 如 ifOperStatus==1 的接口数 / 全部接口数 → "5/14 up"。
func buildRatioView(currentValues []storage.CurrentValue, c domain.CardDef, view *domain.CardView) {
	if len(c.Series) == 0 {
		view.Unsupported = true
		return
	}
	s := c.Series[0]
	match := s.Match
	if match == nil {
		view.Unsupported = true
		return
	}
	target := *match
	total := 0
	count := 0
	for _, cv := range currentValues {
		group, symbol, _ := parseSeriesKey(cv.SeriesKey)
		if s.Group != "" && group != s.Group {
			continue
		}
		if symbol != s.Symbol {
			continue
		}
		total++
		if cv.Value != nil && *cv.Value == target {
			count++
		}
	}
	label := s.Label
	if label == "" {
		label = c.Name
	}
	view.Ratio = &domain.CardRatioView{
		Label: label,
		Match: count,
		Total: total,
		Icon:  s.Icon,
	}
}

// buildRateView 组装 rate 卡：分子/分母各聚合一个指标的最新值后相除，
// 结果按 Decimals（0~6，默认 2）取整。分母为 0 或任一侧无数据时 value 置 nil（前端显示 -）。
func buildRateView(currentValues []storage.CurrentValue, c domain.CardDef, view *domain.CardView) {
	r := c.Rate
	if r == nil || r.Numerator.Symbol == "" || r.Denominator.Symbol == "" {
		view.Unsupported = true
		return
	}
	// match 按侧定义匹配当前值（group 留空匹配任意组，跨组按 symbol），
	// 通过后还需 seriesPassesFilters 的聚合前过滤（实例匹配 + 值条件，留空恒通过）。
	match := func(s domain.CardSeries, group, symbol string, cv storage.CurrentValue) bool {
		return symbol == s.Symbol && (s.Group == "" || group == s.Group) && seriesPassesFilters(cv, s)
	}
	var num, den []storage.CurrentValue
	for _, cv := range currentValues {
		group, symbol, _ := parseSeriesKey(cv.SeriesKey)
		if match(r.Numerator, group, symbol, cv) {
			num = append(num, cv)
		}
		if match(r.Denominator, group, symbol, cv) {
			den = append(den, cv)
		}
	}
	numV := aggregateValues(r.Numerator.AggOr(domain.CardAggSum), num)
	denV := aggregateValues(r.Denominator.AggOr(domain.CardAggSum), den)
	var val *float64
	if numV != nil && denV != nil && *denV != 0 {
		q := *numV / *denV
		decimals := r.Decimals
		if decimals < 0 {
			decimals = 0
		} else if decimals > 6 {
			decimals = 6
		}
		p := math.Pow10(decimals)
		q = math.Round(q*p) / p
		val = &q
	}
	label := r.Label
	if label == "" {
		label = c.Name
	}
	view.Rate = &domain.CardRateView{
		Label:       label,
		Icon:        r.Icon,
		Value:       val,
		Numerator:   numV,
		Denominator: denV,
		Unit:        r.Unit,
		Decimals:    clampRateDecimals(r.Decimals),
	}
}

// seriesPassesFilters 判断一个当前值是否通过 rate 卡的聚合前过滤：
// Filters 实例匹配（Label = "instance" 实例键、发现宏名或指标名；Op contains/eq/neq/re/nre，AND 组合）
// + ValueCond 数值/文本条件（数值族 eq/ne/gt/gte/lt/lte 作用于数值指标值；
// 文本族 contains/ncontains/re/nre 作用于文本指标值 text_value）。
// 未配置任何条件时恒通过（向后兼容）。
// 匹配字段缺失时回退到文本值（text_value），仍为空视为不匹配，避免静默混入聚合；
// 非法正则/非数字 validateCards 保存时已拦截，运行时兜底为不通过。
func seriesPassesFilters(cv storage.CurrentValue, s domain.CardSeries) bool {
	for _, f := range s.Filters {
		// label 与 value 全空 = 未配置（前端条件行为懒初始化），跳过
		if f.Label == "" && f.Value == "" {
			continue
		}
		hay := filterHaystack(cv, f.Label)
		pass := false
		switch f.Op {
		case "contains":
			// 不区分大小写（Grafana filter-by-values 惯例）：
			// 「包含 eth」应命中 GigabitEthernet/Ethernet 的任意大小写形式
			pass = strings.Contains(strings.ToLower(hay), strings.ToLower(f.Value))
		case "eq":
			pass = hay == f.Value
		case "neq":
			pass = hay != f.Value
		case "re", "nre":
			ok, err := regexp.MatchString(f.Value, hay)
			if err != nil {
				return false
			}
			pass = ok
			if f.Op == "nre" {
				pass = !ok
			}
		}
		if !pass {
			return false
		}
	}
	if s.ValueCond != nil {
		// op 为空 = 未配置（前端条件行懒初始化），跳过
		if s.ValueCond.Op == "" {
			return true
		}
		switch s.ValueCond.Op {
		case "contains", "ncontains", "re", "nre":
			// 文本族作用于文本指标值
			hay := cv.TextValue
			pass := false
			switch s.ValueCond.Op {
			case "contains":
				pass = strings.Contains(strings.ToLower(hay), strings.ToLower(s.ValueCond.Value))
			case "ncontains":
				pass = !strings.Contains(strings.ToLower(hay), strings.ToLower(s.ValueCond.Value))
			case "re", "nre":
				ok, err := regexp.MatchString(s.ValueCond.Value, hay)
				if err != nil {
					return false
				}
				pass = ok
				if s.ValueCond.Op == "nre" {
					pass = !ok
				}
			}
			if !pass {
				return false
			}
		default:
			// 数值族作用于数值指标值
			if cv.Value == nil {
				return false
			}
			thr, err := strconv.ParseFloat(s.ValueCond.Value, 64)
			if err != nil {
				return false
			}
			v := *cv.Value
			switch s.ValueCond.Op {
			case "eq":
				if v != thr {
					return false
				}
			case "ne":
				if v == thr {
					return false
				}
			case "gt":
				if v <= thr {
					return false
				}
			case "gte":
				if v < thr {
					return false
				}
			case "lt":
				if v >= thr {
					return false
				}
			case "lte":
				if v > thr {
					return false
				}
			default:
				return false
			}
		}
	}
	return true
}

// filterHaystack 返回实例匹配的匹配文本：实例键（label=instance）、
// 发现宏 labels[label]，缺失时回退文本指标值（支持按指标名匹配其文本值），仍空则为空串。
func filterHaystack(cv storage.CurrentValue, label string) string {
	if label == "instance" {
		_, _, inst := parseSeriesKey(cv.SeriesKey)
		return inst
	}
	if v, ok := cv.Labels[label]; ok {
		return v
	}
	return cv.TextValue
}

// clampRateDecimals 把小数位钳制到 0~6（0 = 整数）；UI 新建卡默认 2 由前端初始化承担。
func clampRateDecimals(d int) int {
	if d < 0 {
		return 0
	}
	if d > 6 {
		return 6
	}
	return d
}
