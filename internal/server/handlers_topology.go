package server

// handlers_topology.go：多拓扑图 API（Zabbix Map / Cacti Weathermap 模式）。
//
//	GET    /api/topology/maps                图列表（含计数）
//	POST   /api/topology/maps                新建图
//	PUT    /api/topology/maps/{id}           改名/描述/画布尺寸
//	DELETE /api/topology/maps/{id}           删图（级联）
//	GET    /api/topology/maps/{id}/graph     图渲染数据（静态结构+线上实时值，数据面过滤）
//	POST   /api/topology/maps/{id}/nodes     加入设备元素
//	PUT    /api/topology/nodes/{id}          元素坐标/标签/图标（拖拽保存共用）
//	DELETE /api/topology/nodes/{id}          移除元素
//	POST   /api/topology/maps/{id}/links     建连线
//	POST   /api/topology/maps/{id}/links/auto 依据 LLDP 邻居一键生成连线
//	PUT    /api/topology/links/{id}          连线标签/线上指标配置
//	DELETE /api/topology/links/{id}          删连线
//	GET    /api/topology/icons               图标列表
//	POST   /api/topology/icons               导入图标
//	DELETE /api/topology/icons/{id}          删除图标
//
// 数据面：图数据按 scope 过滤——设备不可见的元素隐藏，两端不可见的连线隐藏。
// 线上实时值：metrics_a/b 存端点设备上的系列键列表（无 d{device}/ 前缀），查 current_value 解析。
import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
	"go-mon/internal/template"

	"github.com/jackc/pgx/v5/pgconn"
)

// metricKeyRe 限定线上指标键格式：指标[/实例…] 或 组/指标[/实例…]（段≤90 字符×9 段；
// 允许单段 = 纯指标省写，与展示指标宏「指标/实例 → 组/指标 → 指标」回退体系配套）。
var metricKeyRe = regexp.MustCompile(`^[A-Za-z0-9_.\-]+(?:/[^/\x00]{0,90}){0,8}$`)

// sanitizeMetric 规范化线上指标键：去掉 d{id}/ 前缀（允许前端直接回传完整键），校验格式。
func sanitizeMetric(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	if strings.HasPrefix(s, "d") {
		if i := strings.Index(s, "/"); i > 1 {
			s = s[i+1:]
		}
	}
	if !metricKeyRe.MatchString(s) || len(s) > 200 {
		return "", fmt.Errorf("invalid metric key")
	}
	// RE2 无负向前瞻，段级黑名单在代码里补：拒绝 "."/".."/空段（防相对路径式键与 a//b 空段键）
	for _, seg := range strings.Split(s, "/") {
		if seg == "." || seg == ".." || seg == "" {
			return "", fmt.Errorf("invalid metric key")
		}
	}
	return s, nil
}

// ---- 图 CRUD ----

func (s *Server) handleListTopoMaps(w http.ResponseWriter, r *http.Request) {
	maps, err := s.store.ListTopoMaps(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list topo maps failed")
		return
	}
	if maps == nil {
		maps = []storage.TopoMap{}
	}
	writeJSON(w, http.StatusOK, maps)
}

func (s *Server) handleCreateTopoMap(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "名称不能为空")
		return
	}
	if p.Width <= 0 {
		p.Width = 1600
	}
	if p.Height <= 0 {
		p.Height = 900
	}
	id, err := s.store.CreateTopoMap(r.Context(), &storage.TopoMap{
		Name: p.Name, Description: strings.TrimSpace(p.Description), Width: p.Width, Height: p.Height,
	})
	if err != nil {
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "拓扑图名称已存在")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) handleUpdateTopoMap(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid map id")
		return
	}
	var p struct {
		Name        string `json:"name"`
		Description string `json:"description"`
		Width       int    `json:"width"`
		Height      int    `json:"height"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "名称不能为空")
		return
	}
	if p.Width <= 0 || p.Height <= 0 {
		writeError(w, http.StatusBadRequest, "画布尺寸不合法")
		return
	}
	if err := s.store.UpdateTopoMap(r.Context(), id, p.Name, strings.TrimSpace(p.Description), p.Width, p.Height); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "map not found")
			return
		}
		if errors.Is(err, storage.ErrDuplicate) {
			writeError(w, http.StatusConflict, "拓扑图名称已存在")
			return
		}
		writeError(w, http.StatusInternalServerError, "update map failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteTopoMap(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid map id")
		return
	}
	if err := s.store.DeleteTopoMap(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "map not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete map failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleGetTopoGraph 返回一张图的渲染数据：静态结构（固定坐标+图标）+ 线上实时值。
func (s *Server) handleGetTopoGraph(w http.ResponseWriter, r *http.Request) {
	mapID, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid map id")
		return
	}
	m, err := s.store.GetTopoMap(r.Context(), mapID)
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "map not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "get map failed")
		return
	}

	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list devices failed")
		return
	}
	byDevice := make(map[int64]domain.Device, len(devices))
	visible := make(map[int64]bool, len(devices))
	for _, d := range devices {
		byDevice[d.ID] = d
		visible[d.ID] = true
	}
	if set, limited := scopeDeviceSet(r); limited {
		for id := range visible {
			if !set[id] {
				delete(visible, id)
			}
		}
	}

	nodes, err := s.store.ListTopoNodesByMap(r.Context(), mapID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list nodes failed")
		return
	}
	// 数据面过滤：设备不可见的元素隐藏；隐藏元素的连线随之失效。
	// 图片元素与 external 元素不关联设备，不参与设备可见性过滤（对全部查看者可见）。
	// external 元素（拖动过位置的未纳管邻居）拆出单独处理：不进常规节点渲染，
	// 由 buildExternalGraph 按 LLDP 身份命中后与邻居快照一起呈现（消失的邻居仍可手动删除）。
	nodeDev := make(map[int64]int64, len(nodes)) // topo node id → device id（图片/external 元素为 0）
	gnodes := make([]storage.TopoGraphDevice, 0, len(nodes))
	extPersisted := make([]storage.TopoNode, 0, len(nodes))
	for _, n := range nodes {
		if n.NodeType == "external" {
			extPersisted = append(extPersisted, n)
			continue
		}
		if n.NodeType != "image" && !visible[n.DeviceID] {
			continue
		}
		d := byDevice[n.DeviceID] // 图片元素 byDevice[0] = 零值，Name/Host/Status 留空
		nodeDev[n.ID] = n.DeviceID
		gnodes = append(gnodes, storage.TopoGraphDevice{
			ID: n.ID, DeviceID: n.DeviceID, NodeType: n.NodeType, Name: d.Name, Host: d.Host,
			Status: string(d.Status), X: n.X, Y: n.Y, Label: n.Label, Icon: n.Icon, SubLabel: n.SubLabel,
		})
	}
	sort.Slice(gnodes, func(i, j int) bool { return gnodes[i].ID < gnodes[j].ID })

	links, err := s.store.ListTopoLinksByMap(r.Context(), mapID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list links failed")
		return
	}
	glinks := make([]storage.TopoLinkView, 0, len(links))
	linkMetrics := make(map[string]storage.TopoLinkVal, len(links)) // key = linkID 字符串（与前端一致）
	metas := newMetricMetaCache(s, r.Context())
	for _, l := range links {
		devA, okA := nodeDev[l.NodeA]
		devB, okB := nodeDev[l.NodeB]
		if !okA || !okB {
			continue
		}
		glinks = append(glinks, storage.TopoLinkView{
			ID: l.ID, NodeA: l.NodeA, NodeB: l.NodeB, DevA: devA, DevB: devB,
			Label: l.Label, Style: l.Style, MetricsA: l.MetricsA, MetricsB: l.MetricsB,
			BandwidthA: l.BandwidthA, BandwidthB: l.BandwidthB,
		})
		val := storage.TopoLinkVal{}
		fillLinkSide(&val.A, &metas, r, devA, l.MetricsA, l.BandwidthA)
		fillLinkSide(&val.B, &metas, r, devB, l.MetricsB, l.BandwidthB)
		linkMetrics[strconv.FormatInt(l.ID, 10)] = val
	}

	// 落库 external 元素（未纳管邻居，「LLDP 连线」添加或拖动落库）：由
	// buildExternalGraph 按 LLDP 身份命中后与邻居快照一起呈现（dashed 虚线随
	// 快照动态生成；邻居消失后元素保留，需手动删除）。未落库的邻居不上图——
	// 由「LLDP 连线」统一添加，避免加设备后图面被邻居自动填满。
	if nodeCount := len(gnodes); nodeCount > 0 {
		onMap := make([]int64, 0, nodeCount)
		for _, gn := range gnodes {
			if gn.DeviceID > 0 {
				onMap = append(onMap, gn.DeviceID)
			}
		}
		if neighbors, err := s.store.ListNeighborsForDevices(r.Context(), onMap); err == nil {
			byHost, byName := peerDeviceIndexes(devices)
			ext := buildExternalGraph(gnodes, neighbors, byHost, byName, visible, extPersisted)
			gnodes = append(gnodes, ext.Nodes...)
			glinks = append(glinks, ext.Links...)
		}
	}

	// 节点下方文字的指标宏实时值：宏语法与连线标签一致 {设备名:指标键}（设备名=图上节点显示名
	// 或任意受管设备名，图片元素亦可引用）；{指标键}（无冒号）兼容旧格式 = 本节点设备指标。
	// 设备名解析：图上节点显示名优先（自定义 label 覆盖同名设备），再补全量设备表——
	// 节点文字宏可引用任意受管设备（不要求设备摆在图上），与总览文字卡取值语义一致。
	// 按设备名分组查询下发（bandwidth=0 不算利用率）；无有效宏的节点不进 map，避免空对象下发。
	devByName := make(map[string]int64, len(gnodes))
	for _, gn := range gnodes {
		if gn.DeviceID > 0 {
			devByName[nodeDisplayName(gn)] = gn.DeviceID
		}
	}
	if devs, err := s.store.ListDevices(r.Context()); err == nil {
		for _, d := range devs {
			if _, ok := devByName[d.Name]; !ok {
				devByName[d.Name] = d.ID
			}
		}
	}
	nodeValues := make(map[string]map[string]storage.LinkSideVal, len(gnodes))
	for _, gn := range gnodes {
		sides := subLabelSides(gn, devByName)
		if len(sides) == 0 {
			continue
		}
		vals := make(map[string]storage.LinkSideVal, len(sides))
		for name, keys := range sides {
			var side storage.LinkSideVal
			fillLinkSide(&side, &metas, r, devByName[name], keys, 0)
			vals[name] = side
		}
		nodeValues[strconv.FormatInt(gn.ID, 10)] = vals
	}

	writeJSON(w, http.StatusOK, storage.TopoGraphView{
		Map: m, Nodes: gnodes, Links: glinks, Values: linkMetrics, NodeValues: nodeValues, Generated: time.Now(),
	})
}

// currentSeries 解析设备上某系列键的当前值记录（键 = d{device}/{metric}）。metric 支持
// 组/指标[/实例] 全写或 指标[/实例] 省写，匹配回退顺序与总览仪表盘 findSeries（web/src/macros.js
// 体系）一致：① 指标/实例（无实例系列退化为纯指标）② 组/指标[/实例] ③ 纯指标。
// 值为空（文本指标/尚未写入数值）也返回记录，供实例标签展示使用。
func (s *Server) currentSeries(r *http.Request, deviceID int64, metric string) *storage.CurrentValue {
	cvs, err := s.store.ListCurrentValues(r.Context(), deviceID)
	if err != nil {
		return nil
	}
	return matchCurrentValue(cvs, deviceID, metric)
}

// matchCurrentValue 在设备当前值列表中解析 metric 键（纯函数，便于单测），回退顺序同上。
func matchCurrentValue(cvs []storage.CurrentValue, deviceID int64, metric string) *storage.CurrentValue {
	prefix := fmt.Sprintf("d%d/", deviceID)
	match := func(keyOf func(group, symbol, inst string) string) *storage.CurrentValue {
		for i := range cvs {
			group, rest, ok := strings.Cut(strings.TrimPrefix(cvs[i].SeriesKey, prefix), "/")
			if !ok {
				continue // 键不足两段（异常数据）跳过
			}
			symbol, inst, _ := strings.Cut(rest, "/")
			if keyOf(group, symbol, inst) == metric {
				return &cvs[i]
			}
		}
		return nil
	}
	// ① 指标/实例（如 ifHCInOctets/3；无实例系列退化为纯指标 sysUptime）
	if cv := match(func(_, symbol, inst string) string {
		if inst != "" {
			return symbol + "/" + inst
		}
		return symbol
	}); cv != nil {
		return cv
	}
	// ② 组/指标[/实例]（如 system/sysUptime、interfaces/ifHCInOctets/3）
	if cv := match(func(group, symbol, inst string) string {
		if inst != "" {
			return group + "/" + symbol + "/" + inst
		}
		return group + "/" + symbol
	}); cv != nil {
		return cv
	}
	// ③ 纯指标（带实例系列的裸 symbol，如 ifHCInOctets）
	return match(func(_, symbol, _ string) string { return symbol })
}

// metricMetaCache 请求级缓存：设备 → 模板展示元数据（指标名/单位/实例标签模板）。
// 同一设备的模板集合只查询与解析一次，供多条连线与系列列表复用。
type metricMetaCache struct {
	s   *Server
	ctx context.Context
	m   map[int64]template.MetricMeta
}

func newMetricMetaCache(s *Server, ctx context.Context) metricMetaCache {
	return metricMetaCache{s: s, ctx: ctx, m: map[int64]template.MetricMeta{}}
}

// get 返回设备挂载模板的展示元数据（无模板或查询失败返回空 meta，展示层回退原始键）。
func (c *metricMetaCache) get(deviceID int64) template.MetricMeta {
	if m, ok := c.m[deviceID]; ok {
		return m
	}
	meta := template.MetricMeta{
		Units: map[string]string{}, Names: map[string]string{}, GroupLabels: map[string]string{},
	}
	if d, err := c.s.store.GetDevice(c.ctx, deviceID); err == nil && len(d.TemplateIDs) > 0 {
		if tpls, err := c.s.store.GetTemplatesByIDs(c.ctx, d.TemplateIDs); err == nil {
			for _, t := range tpls {
				mergeMetricMeta(&meta, template.ExtractMetricMeta(t.Yaml))
			}
		}
	}
	c.m[deviceID] = meta
	return meta
}

// mergeMetricMeta 合并多模板的展示元数据（先到先得，与卡片视图多模板合并规则一致）。
func mergeMetricMeta(dst *template.MetricMeta, src template.MetricMeta) {
	for k, v := range src.Units {
		if _, ok := dst.Units[k]; !ok {
			dst.Units[k] = v
		}
	}
	for k, v := range src.Names {
		if _, ok := dst.Names[k]; !ok {
			dst.Names[k] = v
		}
	}
	for k, v := range src.GroupLabels {
		if _, ok := dst.GroupLabels[k]; !ok {
			dst.GroupLabels[k] = v
		}
	}
}

// fillLinkSide 填充连线单侧全部槽位的实时值与展示元数据（label=实例别名、name=指标名、unit=模板单位），
// 并在配置了带宽且首指标有值时计算利用率（util = 值/带宽*100）。
func fillLinkSide(side *storage.LinkSideVal, metas *metricMetaCache, r *http.Request, deviceID int64, metrics []string, bandwidth int64) {
	// 图片元素端（deviceID=0）无设备无采集数据，不产生任何槽位值
	if len(metrics) == 0 || deviceID <= 0 {
		return
	}
	meta := metas.get(deviceID)
	n := len(metrics)
	side.Metrics = append([]string{}, metrics...)
	side.Values = make([]*float64, n)
	side.Names = make([]string, n)
	side.Labels = make([]string, n)
	side.Units = make([]string, n)
	for i, metric := range metrics {
		group, symbol := splitMetricKey(metric)
		key := group + "/" + symbol
		side.Names[i], side.Units[i] = meta.Names[key], meta.Units[key]
		cv := metas.s.currentSeries(r, deviceID, metric)
		if cv == nil {
			continue
		}
		side.Labels[i] = instanceLabel(*cv, meta.GroupLabels[group])
		if cv.Value != nil {
			v := *cv.Value
			side.Values[i] = &v
		}
	}
	if bandwidth > 0 && side.Values[0] != nil && *side.Values[0] >= 0 {
		u := *side.Values[0] / float64(bandwidth) * 100
		side.Util = &u
	}
}

// splitMetricKey 取线上指标键前两段：group/symbol（键形如 group/symbol[/instance...]）；
// 单段键（纯指标省写）视为无组段。
func splitMetricKey(metric string) (string, string) {
	group, rest, ok := strings.Cut(metric, "/")
	if !ok {
		return "", metric // 单段键：无组段，整段即指标
	}
	symbol, _, _ := strings.Cut(rest, "/")
	return group, symbol
}

// subLabelMacroRe 匹配节点下方文字中的 {…} 片段（与前端渲染规则同一语法）。
var subLabelMacroRe = regexp.MustCompile(`\{([^{}]+)\}`)

// nodeDisplayName 节点显示名（自定义标签优先，回退设备名；与前端 nodeName 同规则）。
func nodeDisplayName(gn storage.TopoGraphDevice) string {
	if gn.Label != "" {
		return gn.Label
	}
	return gn.Name
}

// subLabelSides 解析节点下方文字的宏引用：{设备名:指标键}（设备名=图上节点显示名或任意受管
// 设备名）→ 该设备；{指标键}（无冒号，兼容旧格式）→ 本节点设备。指标键经 sanitizeMetric 校验
// （自动去 d{id}/ 前缀），按设备名分组去重保序；无法归属的片段忽略（前端字面显示）。
// 返回 map[设备显示名]指标键列表，供按设备查询实时值后填入 node_values[nodeID]。
func subLabelSides(gn storage.TopoGraphDevice, devByName map[string]int64) map[string][]string {
	out := map[string][]string{}
	seen := map[string]bool{}
	for _, m := range subLabelMacroRe.FindAllStringSubmatch(gn.SubLabel, -1) {
		name, devID, key := nodeDisplayName(gn), gn.DeviceID, m[1]
		if i := strings.Index(m[1], ":"); i > 0 {
			name, key = m[1][:i], m[1][i+1:]
			devID = devByName[name]
		}
		if devID <= 0 {
			continue
		}
		ck, err := sanitizeMetric(key)
		if err != nil || ck == "" || seen[name+"\x00"+ck] {
			continue
		}
		seen[name+"\x00"+ck] = true
		out[name] = append(out[name], ck)
	}
	return out
}

// ---- 元素（节点） ----

func (s *Server) handleCreateTopoNode(w http.ResponseWriter, r *http.Request) {
	mapID, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid map id")
		return
	}
	var p struct {
		DeviceID    int64   `json:"device_id"`
		NodeType    string  `json:"node_type"`
		X           float64 `json:"x"`
		Y           float64 `json:"y"`
		Label       string  `json:"label"`
		Icon        string  `json:"icon"`
		SubLabel    string  `json:"sub_label"`
		IdentityKey string  `json:"identity_key"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	nodeType := p.NodeType
	if nodeType == "" {
		nodeType = "device"
	}
	// external = 未纳管邻居落位元素（拖动虚拟节点松手时由前端落库）：不关联设备，
	// 以 identity_key 记住 LLDP 身份（graph 生成时命中即复用坐标），label 兜底显示名
	if nodeType != "device" && nodeType != "image" && nodeType != "external" {
		writeError(w, http.StatusBadRequest, "未知的元素类型")
		return
	}
	// 图片元素：不关联设备（device_id 落库 NULL），仅要求选定图标（拓扑图标库，含预设）
	if nodeType == "image" {
		p.DeviceID = 0
		if strings.TrimSpace(p.Icon) == "" {
			writeError(w, http.StatusBadRequest, "图片元素须选择图标")
			return
		}
	} else if nodeType == "external" {
		p.DeviceID = 0
		if strings.TrimSpace(p.IdentityKey) == "" {
			writeError(w, http.StatusBadRequest, "external 元素须携带身份键")
			return
		}
	} else if p.DeviceID == 0 {
		writeError(w, http.StatusBadRequest, "device_id required")
		return
	}
	if _, err := s.store.GetTopoMap(r.Context(), mapID); err != nil {
		writeError(w, http.StatusNotFound, "map not found")
		return
	}
	if nodeType == "device" && !deviceAllowed(r, p.DeviceID) {
		writeForbidden(w, "无权添加该设备")
		return
	}
	id, err := s.store.CreateTopoNode(r.Context(), &storage.TopoNode{
		MapID: mapID, DeviceID: p.DeviceID, NodeType: nodeType,
		X: p.X, Y: p.Y, Label: strings.TrimSpace(p.Label), Icon: p.Icon, SubLabel: strings.TrimSpace(p.SubLabel),
		IdentityKey: strings.TrimSpace(p.IdentityKey),
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) handleUpdateTopoNode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	var p struct {
		X        float64 `json:"x"`
		Y        float64 `json:"y"`
		Label    *string `json:"label"`
		Icon     *string `json:"icon"`
		SubLabel *string `json:"sub_label"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// 取现值做部分更新（拖拽保存只带坐标，不覆盖标签/图标）
	cur, err := s.store.GetTopoNode(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	// external/image 元素不关联设备，跳过设备数据面校验（图内元素对管理者一律可编辑）
	if cur.NodeType == "device" && !deviceAllowed(r, cur.DeviceID) {
		writeForbidden(w, "无权编辑该元素")
		return
	}
	label, icon, subLabel := cur.Label, cur.Icon, cur.SubLabel
	if p.Label != nil {
		label = strings.TrimSpace(*p.Label)
	}
	if p.Icon != nil {
		icon = strings.TrimSpace(*p.Icon)
	}
	if p.SubLabel != nil {
		subLabel = strings.TrimSpace(*p.SubLabel)
	}
	if err := s.store.UpdateTopoNode(r.Context(), id, p.X, p.Y, label, icon, subLabel); err != nil {
		writeError(w, http.StatusInternalServerError, "update node failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteTopoNode(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid node id")
		return
	}
	cur, err := s.store.GetTopoNode(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusNotFound, "node not found")
		return
	}
	// external/image 元素不关联设备，跳过设备数据面校验（图内元素对管理者一律可删除）
	if cur.NodeType == "device" && !deviceAllowed(r, cur.DeviceID) {
		writeForbidden(w, "无权删除该元素")
		return
	}
	if err := s.store.DeleteTopoNode(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "delete node failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- 连线 ----

// topoLinkPayload 连线创建/更新共用请求体（每侧指标列表 + 带宽上限 bps；update 忽略 node 字段）。
type topoLinkPayload struct {
	NodeA      int64    `json:"node_a"`
	NodeB      int64    `json:"node_b"`
	Label      string   `json:"label"`
	Style      string   `json:"style"`
	MetricsA   []string `json:"metrics_a"`
	MetricsB   []string `json:"metrics_b"`
	BandwidthA int64    `json:"bandwidth_a"`
	BandwidthB int64    `json:"bandwidth_b"`
}

// linkStyles 连线线条样式合法值（空串 = 实线默认）。
// 静态：solid 实线 / thick 粗实线 / dashed 虚线 / longdash 长虚线 / dotted 点线 / dashdot 点划线
// 动画：flow 流动虚线 / antline 蚂蚁线 / pulse 呼吸闪烁 / blink 急促闪烁 / rainbow 彩虹流光
var linkStyles = map[string]bool{
	"": true, "solid": true, "thick": true,
	"dashed": true, "longdash": true, "dotted": true, "dashdot": true,
	"flow": true, "antline": true, "pulse": true, "blink": true, "rainbow": true,
}

// sanitizeMetrics 逐项校验/规范化系列键列表；空串项跳过（不生成槽位）。
func sanitizeMetrics(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, m := range list {
		s, err := sanitizeMetric(m)
		if err != nil {
			return nil, fmt.Errorf("指标键 %q 格式不合法", m)
		}
		if s != "" {
			out = append(out, s)
		}
	}
	return out, nil
}

func (s *Server) handleCreateTopoLink(w http.ResponseWriter, r *http.Request) {
	mapID, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid map id")
		return
	}
	var p topoLinkPayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if p.NodeA == 0 || p.NodeB == 0 {
		writeError(w, http.StatusBadRequest, "node_a and node_b are required")
		return
	}
	metricsA, err := sanitizeMetrics(p.MetricsA)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	metricsB, err := sanitizeMetrics(p.MetricsB)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if p.BandwidthA < 0 || p.BandwidthB < 0 {
		writeError(w, http.StatusBadRequest, "带宽不能为负数")
		return
	}
	if !linkStyles[p.Style] {
		writeError(w, http.StatusBadRequest, "未知的线条样式")
		return
	}
	// 数据面校验：两端元素的设备都需可见（图片元素无设备，直接放行）
	for _, nid := range []int64{p.NodeA, p.NodeB} {
		cur, err := s.store.GetTopoNode(r.Context(), nid)
		if err != nil {
			writeError(w, http.StatusNotFound, "node not found")
			return
		}
		if cur.MapID != mapID {
			writeError(w, http.StatusBadRequest, "node 不属于该拓扑图")
			return
		}
		if cur.NodeType != "image" && !deviceAllowed(r, cur.DeviceID) {
			writeForbidden(w, "无权连接该设备")
			return
		}
	}
	id, err := s.store.CreateTopoLink(r.Context(), &storage.TopoLink{
		MapID: mapID, NodeA: p.NodeA, NodeB: p.NodeB,
		Label: strings.TrimSpace(p.Label), Style: p.Style, MetricsA: metricsA, MetricsB: metricsB,
		BandwidthA: p.BandwidthA, BandwidthB: p.BandwidthB,
	})
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

func (s *Server) handleUpdateTopoLink(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid link id")
		return
	}
	var p topoLinkPayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	metricsA, err := sanitizeMetrics(p.MetricsA)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	metricsB, err := sanitizeMetrics(p.MetricsB)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if p.BandwidthA < 0 || p.BandwidthB < 0 {
		writeError(w, http.StatusBadRequest, "带宽不能为负数")
		return
	}
	if !linkStyles[p.Style] {
		writeError(w, http.StatusBadRequest, "未知的线条样式")
		return
	}
	err = s.store.UpdateTopoLink(r.Context(), id, &storage.TopoLink{
		Label: strings.TrimSpace(p.Label), Style: p.Style, MetricsA: metricsA, MetricsB: metricsB,
		BandwidthA: p.BandwidthA, BandwidthB: p.BandwidthB,
	})
	if err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "link not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "update link failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteTopoLink(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid link id")
		return
	}
	if err := s.store.DeleteTopoLink(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "link not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete link failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// ---- 图标库 ----

var iconContentTypes = map[string]bool{
	"image/png": true, "image/jpeg": true, "image/webp": true,
	"image/gif": true, "image/svg+xml": true, "image/x-icon": true,
}

// maxIconBytes 图标解码后上限 512KB（防滥用；拓扑图标实际都很小）。
const maxIconBytes = 512 * 1024

func (s *Server) handleListTopoIcons(w http.ResponseWriter, r *http.Request) {
	icons, err := s.store.ListTopoIcons(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list icons failed")
		return
	}
	if icons == nil {
		icons = []storage.TopoIcon{}
	}
	writeJSON(w, http.StatusOK, icons)
}

func (s *Server) handleCreateTopoIcon(w http.ResponseWriter, r *http.Request) {
	var p struct {
		Name        string `json:"name"`
		ContentType string `json:"content_type"`
		Data        string `json:"data"` // base64
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	if p.Name == "" || len(p.Name) > 100 {
		writeError(w, http.StatusBadRequest, "图标名称必填且不超过 100 字符")
		return
	}
	if !iconContentTypes[p.ContentType] {
		writeError(w, http.StatusBadRequest, "仅支持 png/jpeg/webp/gif/svg/ico 格式")
		return
	}
	raw, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil || len(raw) == 0 {
		writeError(w, http.StatusBadRequest, "图标数据必须是有效 base64")
		return
	}
	if len(raw) > maxIconBytes {
		writeError(w, http.StatusBadRequest, "图标超过 512KB 限制")
		return
	}
	id, err := s.store.CreateTopoIcon(r.Context(), p.Name, p.ContentType, p.Data)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateTopoIcon 更新导入图标的名称与分类（改名时存储层级联同步 topo_nodes.icon 引用）。
func (s *Server) handleUpdateTopoIcon(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid icon id")
		return
	}
	var p struct {
		Name     string `json:"name"`
		Category string `json:"category"`
	}
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Category = strings.TrimSpace(p.Category)
	if p.Name == "" || len(p.Name) > 100 {
		writeError(w, http.StatusBadRequest, "图标名称必填且不超过 100 字符")
		return
	}
	if strings.HasPrefix(p.Name, "preset:") {
		writeError(w, http.StatusBadRequest, "图标名称不能以 preset: 开头")
		return
	}
	if err := s.store.UpdateTopoIcon(r.Context(), id, p.Name, p.Category); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			writeError(w, http.StatusBadRequest, "图标名称已存在")
			return
		}
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "icon not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "update icon failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleDeleteTopoIcon(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid icon id")
		return
	}
	if err := s.store.DeleteTopoIcon(r.Context(), id); err != nil {
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "icon not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "delete icon failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAutoTopoLinks 依据 LLDP 邻居快照一键同步拓扑（整改 F-3）：
// ① 图内设备间自动连线：匹配规则与设备详情页邻居视图一致（matchNeighborPeer），
//   对端不在系统内无法连线；只新增缺失连线、不改动已有连线（避免覆盖手工配置的
//   标签/线上指标/带宽）；双向邻居记录经 a/b 归一化天然去重。
// ② 未纳管邻居元素入图：对端不属于系统内任何设备的邻居作为 external 元素加入
//   本图（collectExternalNodes，身份键去重、已在图上的不动）——这是未纳管邻居
//   进图的唯一入口，添加设备后图面保持干净，由用户决定何时引入邻居。
// 返回 created/skipped/unmatched/elements 计数。
// 生成的连线不写常驻标签（LibreNMS netmap 风格：图面保持整洁，端口明细
// 在设备详情页「LLDP 邻居」卡查看，连线悬停 tooltip 显示两端设备）。
func (s *Server) handleAutoTopoLinks(w http.ResponseWriter, r *http.Request) {
	mapID, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid map id")
		return
	}
	nodes, err := s.store.ListTopoNodesByMap(r.Context(), mapID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询拓扑元素失败")
		return
	}
	nodeByDev := make(map[int64]storage.TopoNode)
	for _, n := range nodes {
		if n.DeviceID > 0 {
			nodeByDev[n.DeviceID] = n
		}
	}
	if len(nodeByDev) == 0 {
		writeError(w, http.StatusBadRequest, "本图没有设备元素，请先添加设备")
		return
	}
	devIDs := make([]int64, 0, len(nodeByDev))
	for id := range nodeByDev {
		devIDs = append(devIDs, id)
	}
	neighbors, err := s.store.ListNeighborsForDevices(r.Context(), devIDs)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询邻居数据失败")
		return
	}
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询设备失败")
		return
	}
	// 对端设备索引：管理地址 / 系统名（设备改名后 name 即 sysName）
	byHost, byName := peerDeviceIndexes(devices)
	// 已有连线（存储层 a/b 已归一化），跳过避免覆盖手工配置
	existing, err := s.store.ListTopoLinksByMap(r.Context(), mapID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询连线失败")
		return
	}
	linkKey := func(a, b int64) string {
		if a > b {
			a, b = b, a
		}
		return strconv.FormatInt(a, 10) + "-" + strconv.FormatInt(b, 10)
	}
	existingSet := make(map[string]bool, len(existing))
	for _, l := range existing {
		existingSet[linkKey(l.NodeA, l.NodeB)] = true
	}

	// 标签优先端口 id（部分厂商 portDesc 位填的是超长 sysDesc）——保留给手工连线；
	// 自动生成的连线不写常驻标签（LibreNMS netmap 风格，见函数头注释）。
	created, skipped, unmatched := 0, 0, 0
	for devID, ns := range neighbors {
		src, ok := nodeByDev[devID]
		if !ok {
			continue // 设备已不在本图（快照滞后）
		}
		for _, n := range ns {
			peerID := matchNeighborPeer(byHost, byName, n)
			dst, ok2 := nodeByDev[peerID]
			if !ok || peerID == devID || !ok2 {
				unmatched++
				continue
			}
			key := linkKey(src.ID, dst.ID)
			if existingSet[key] {
				skipped++
				continue
			}
			// 数据面校验：对端设备对当前用户可见（与手工连线同口径）
			if !deviceAllowed(r, peerID) {
				unmatched++
				continue
			}
			if _, err := s.store.CreateTopoLink(r.Context(), &storage.TopoLink{
				MapID: mapID,
				NodeA: src.ID,
				NodeB: dst.ID,
				Style: "solid",
			}); err != nil {
				slog.Warn("server: auto topo link create failed", "map", mapID, "err", err)
				unmatched++
				continue
			}
			existingSet[key] = true
			created++
		}
	}

	// ② 未纳管邻居元素入图：对端不属于系统内任何设备的邻居 → external 元素
	//（身份键去重，已在图上的邻居跳过、位置不动）。元素落库后由 buildExternalGraph
	// 按 LLDP 身份呈现并动态生成 dashed 虚线（随邻居快照更新）。
	extKeys := make(map[string]bool)
	for _, n := range nodes {
		if n.NodeType == "external" && n.IdentityKey != "" {
			extKeys[n.IdentityKey] = true
		}
	}
	m, err := s.store.GetTopoMap(r.Context(), mapID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询拓扑图失败")
		return
	}
	newElems := collectExternalNodes(nodeByDev, neighbors, byHost, byName, extKeys, m.Width, m.Height)
	elements := 0
	for i := range newElems {
		newElems[i].MapID = mapID
		if _, err := s.store.CreateTopoNode(r.Context(), &newElems[i]); err != nil {
			slog.Warn("server: auto topo external element create failed", "map", mapID, "err", err)
			continue
		}
		elements++
	}
	writeJSON(w, http.StatusOK, map[string]int{"created": created, "skipped": skipped, "unmatched": unmatched, "elements": elements})
}

// peerDeviceIndexes 建立 LLDP 对端设备匹配索引：管理地址（host）→ 设备、
// 系统名（设备名，设备改名后 name 即 sysName）→ 设备。设备详情页邻居视图
// 与拓扑自动连线共用，保证两处的对端识别口径一致。
func peerDeviceIndexes(devices []domain.Device) (byHost, byName map[string]int64) {
	byHost = make(map[string]int64, len(devices))
	byName = make(map[string]int64, len(devices))
	for _, d := range devices {
		if d.Host != "" {
			byHost[d.Host] = d.ID
		}
		if d.Name != "" {
			byName[d.Name] = d.ID
		}
	}
	return byHost, byName
}

// matchNeighborPeer 三级匹配邻居记录的对端设备，未命中返回 0：
// ① 对端管理地址 = 设备 host ② 对端系统名 = 设备名
// ③ 对端端口 ID = 设备名（H3C Comware 怪癖：lldpRemPortId 位填对端 sysName）。
func matchNeighborPeer(byHost, byName map[string]int64, n domain.LLDPNeighbor) int64 {
	if n.MgmtAddr != "" {
		if id, ok := byHost[n.MgmtAddr]; ok {
			return id
		}
	}
	if n.SysName != "" {
		if id, ok := byName[n.SysName]; ok {
			return id
		}
	}
	if n.PortID != "" {
		if id, ok := byName[n.PortID]; ok {
			return id
		}
	}
	return 0
}

// ---- 未纳管邻居虚拟节点 ----

// externalGraph 是虚拟节点/连线的生成结果（buildExternalGraph 产物，
// 直接并入图渲染数据；节点/连线均为负 ID，与真实 topo 元素区分）。
type externalGraph struct {
	Nodes []storage.TopoGraphDevice
	Links []storage.TopoLinkView
}

// extIdentityKey 虚拟节点去重键：同一对端可能被多台设备报告（如双上联），
// 按管理地址 → 系统名 → chassis id 归并；无法标识的邻居不生成虚拟节点。
func extIdentityKey(n domain.LLDPNeighbor) string {
	switch {
	case n.MgmtAddr != "":
		return "host:" + n.MgmtAddr
	case n.SysName != "":
		return "name:" + n.SysName
	case n.ChassisID != "":
		return "chassis:" + n.ChassisID
	default:
		return ""
	}
}

// extDisplayName 虚拟节点显示名：sysName → 管理地址 → chassis id 兜底。
func extDisplayName(n domain.LLDPNeighbor) string {
	if name := strings.TrimSpace(n.SysName); name != "" {
		return name
	}
	if n.MgmtAddr != "" {
		return n.MgmtAddr
	}
	return n.ChassisID
}

// buildExternalGraph 由 LLDP 邻居数据驱动图上落库的 external 元素（未纳管邻居）
// 呈现并生成虚线连线（纯函数，便于单测）。规则：
//   - 只为图上设备节点（DeviceID>0）生成，图片元素不参与；
//   - 对端命中系统内可见设备（三级匹配且 visible）→ 不生成（系统内对端
//     维持现行为：摆上图 / 自动连线）；
//   - 对端未命中或不可见 → 按 identity_key 命中 extPersisted（图上落库的
//     external 元素 =「LLDP 连线」添加或拖动过位置的邻居）→ 复用正 ID 与保存
//     坐标；未命中 → 不上图（由「LLDP 连线」统一添加，见 collectExternalNodes）；
//   - 每对（父节点，external 元素）生成一条虚线连线（style=dashed，负 ID 自减，
//     不落库、随邻居快照动态生成）。
func buildExternalGraph(gnodes []storage.TopoGraphDevice, neighbors map[int64][]domain.LLDPNeighbor,
	byHost, byName map[string]int64, visible map[int64]bool, extPersisted []storage.TopoNode) externalGraph {
	var out externalGraph
	// 落库 external 元素索引：identity_key → 元素（正 ID、保存坐标/标签）
	persisted := make(map[string]storage.TopoNode, len(extPersisted))
	for _, n := range extPersisted {
		if n.IdentityKey != "" {
			persisted[n.IdentityKey] = n
		}
	}
	emitted := make(map[string]int64)  // 身份键 → 元素节点 ID（同键多父只回填一次节点）
	linked := make(map[[2]int64]bool)  // (父节点ID, 元素ID) 已建连线
	nextLink := int64(-1)
	for _, gn := range gnodes {
		if gn.DeviceID <= 0 {
			continue
		}
		for _, n := range neighbors[gn.DeviceID] {
			// 对端是系统内可见设备（含父设备自身）→ 不是"未纳管"，跳过
			if peer := matchNeighborPeer(byHost, byName, n); peer > 0 && (peer == gn.DeviceID || visible[peer]) {
				continue
			}
			key := extIdentityKey(n)
			if key == "" {
				continue
			}
			p, hit := persisted[key]
			if !hit {
				continue // 未落库的邻居不上图（由「LLDP 连线」统一添加）
			}
			nodeID, ok := emitted[key]
			if !ok {
				nodeID = p.ID
				emitted[key] = nodeID
				out.Nodes = append(out.Nodes, storage.TopoGraphDevice{
					ID: nodeID, DeviceID: 0, NodeType: "external",
					Name: extDisplayName(n), Host: n.MgmtAddr,
					X: p.X, Y: p.Y, Label: p.Label, SubLabel: p.SubLabel, IdentityKey: key,
				})
			}
			pair := [2]int64{gn.ID, nodeID}
			if !linked[pair] {
				linked[pair] = true
				out.Links = append(out.Links, storage.TopoLinkView{
					ID: nextLink, NodeA: gn.ID, NodeB: nodeID, DevA: gn.DeviceID, DevB: 0,
					Style: "dashed",
				})
				nextLink--
			}
		}
	}
	return out
}

// collectExternalNodes 计算本图未落库的未纳管邻居 → 待新增的 external 元素
// （纯函数，便于单测）。handleAutoTopoLinks 用：「LLDP 连线」时把对端不属于
// 系统内任何设备的邻居作为元素加入图（已在图上的邻居按身份键跳过、位置不动），
// 使「LLDP 连线」成为未纳管邻居进图的唯一入口——添加设备后图面保持干净，
// 由用户决定何时引入邻居。位置按父节点右侧列式展开（每 6 个换一列：列距 160 /
// 行距 130，间距须大于节点视觉包络——72px 图标 + 图标下方溢出标签 ~45px），
// 跨设备按身份键去重（首个报告设备认领）。
func collectExternalNodes(nodeByDev map[int64]storage.TopoNode, neighbors map[int64][]domain.LLDPNeighbor,
	byHost, byName map[string]int64, existingKeys map[string]bool, mapW, mapH int) []storage.TopoNode {
	var out []storage.TopoNode
	if mapW <= 0 {
		mapW = 1600
	}
	if mapH <= 0 {
		mapH = 900
	}
	claimed := make(map[string]bool, len(existingKeys)+8)
	for k := range existingKeys {
		claimed[k] = true
	}
	devIDs := make([]int64, 0, len(nodeByDev))
	for id := range nodeByDev {
		devIDs = append(devIDs, id)
	}
	sort.Slice(devIDs, func(i, j int) bool { return devIDs[i] < devIDs[j] }) // map 遍历随机，排序保证落位稳定
	for _, devID := range devIDs {
		pn := nodeByDev[devID]
		k := 0 // 该父节点本轮新增元素的展开计数（已在图上的邻居不占位）
		for _, n := range neighbors[devID] {
			// 对端属于系统内设备（含自身）→ 由设备连线逻辑处理，不生成未纳管元素
			if matchNeighborPeer(byHost, byName, n) > 0 {
				continue
			}
			key := extIdentityKey(n)
			if key == "" || claimed[key] {
				continue
			}
			claimed[key] = true
			// 父节点右侧列式展开：每 6 个换一列（列距 160，行距 130），
			// 过密会图标/标签压线重叠；越界钳入画布
			out = append(out, storage.TopoNode{
				NodeType:    "external",
				X:           clampF(pn.X+150+float64(k/6)*160, 30, float64(mapW-60)),
				Y:           clampF(pn.Y-100+float64(k%6)*130, 30, float64(mapH-90)),
				Label:       extDisplayName(n),
				IdentityKey: key,
			})
			k++
		}
	}
	return out
}

// clampF 将值钳制在 [lo, hi] 区间（虚拟节点落位用，与前端越界钳制口径一致）。
func clampF(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
