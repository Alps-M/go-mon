package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
	"go-mon/internal/storage"
	"go-mon/internal/template"
	"go-mon/internal/tsdb"
)

// authPayload 是设备 API 中的认证字段。
// v2c：community；v3：user + 安全级别 + 协议 + 口令（口令只在创建/显式更新时提供）。
type authPayload struct {
	Version   string            `json:"version"`
	Community string            `json:"community"`
	V3        domain.SNMPV3Auth `json:"v3"`
}

// devicePayload 是创建/更新设备的请求体。
type devicePayload struct {
	Name           string            `json:"name"`
	Host           string            `json:"host"`
	Port           int               `json:"port"`
	TemplateIDs    []int64           `json:"template_ids"`
	GroupID        *int64            `json:"group_id"`
	CardTemplateID *int64            `json:"card_template_id"`
	AgentID        *int64            `json:"agent_id"`
	Auth           authPayload       `json:"auth"`
	Macros         map[string]string `json:"macros"`         // 设备级宏（覆盖全局/模板同名宏）
	CardAutoSize   bool              `json:"card_auto_size"` // 详情页卡片内容自适应高度开关
	// LLDPEnabled 设备级 LLDP 邻居采集开关（指针三态：未传 = 开启默认，兼容旧调用方）。
	LLDPEnabled *bool `json:"lldp_enabled"`
}

func (p *devicePayload) validate() string {
	// Name 允许为空：创建时以 host 占位，首轮采集拿到 sysName 后自动改名；
	// 更新路径仍要求显式命名（见 handleUpdateDevice）。
	if p.Host == "" {
		return "host is required"
	}
	if p.Port == 0 {
		p.Port = 161
	}
	return p.Auth.validate()
}

// validate 补全并校验认证载荷：版本缺省 2c；v3 缺省安全级别/协议并按级别要求口令。
// v2c community 由调用方按场景校验（创建必须、编辑可留空保留原值）。
func (a *authPayload) validate() string {
	if a.Version == "" {
		a.Version = domain.SNMPVersion2c
	}
	switch a.Version {
	case domain.SNMPVersion2c:
		// community 校验由调用方处理（编辑时允许留空）。
	case domain.SNMPVersion3:
		if a.V3.UserName == "" {
			return "auth.v3.user is required"
		}
		if a.V3.SecurityLevel == "" {
			a.V3.SecurityLevel = domain.V3SecurityAuthPriv
		}
		if a.V3.AuthProto == "" {
			a.V3.AuthProto = "SHA256"
		}
		if a.V3.PrivProto == "" {
			a.V3.PrivProto = "AES"
		}
		if a.V3.SecurityLevel != domain.V3SecurityNoAuthNoPriv && a.V3.AuthPass == "" {
			return "auth.v3.auth_pass is required for " + a.V3.SecurityLevel
		}
		if a.V3.SecurityLevel == domain.V3SecurityAuthPriv && a.V3.PrivPass == "" {
			return "auth.v3.priv_pass is required for authPriv"
		}
	default:
		return "auth.version must be 2c or 3"
	}
	return ""
}

// handleGetDevice 返回单台设备。
func (s *Server) handleGetDevice(w http.ResponseWriter, r *http.Request) {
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
	writeJSON(w, http.StatusOK, device)
}

// neighborView 设备详情页邻居行：LLDP 快照原始字段 + 对端设备引用
// （对端在本系统内时回填 id/name，前端渲染为跳转链接；否则展示对端原始标识）。
type neighborView struct {
	domain.LLDPNeighbor
	PeerDeviceID   int64  `json:"peer_device_id,omitempty"`
	PeerDeviceName string `json:"peer_device_name,omitempty"`
}

// handleDeviceNeighbors 返回设备 LLDP 邻居快照（整改 F-3 重构：参考 LibreNMS
// Device → Neighbors 的设备视角信息视图）：
// GET /api/devices/{id}/neighbors → { device_id, updated_at, neighbors: [...] }
// 对端匹配口径与拓扑自动连线一致（peerDeviceIndexes/matchNeighborPeer）；
// 未上报过快照的设备返回空清单 + updated_at=null。
func (s *Server) handleDeviceNeighbors(w http.ResponseWriter, r *http.Request) {
	deviceID, ok := parseIDParam(w, r)
	if !ok {
		return
	}
	ns, snapAt, err := s.store.DeviceNeighborSnapshot(r.Context(), deviceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询邻居数据失败")
		return
	}
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询设备失败")
		return
	}
	byHost, byName := peerDeviceIndexes(devices)
	byID := make(map[int64]domain.Device, len(devices))
	for _, d := range devices {
		byID[d.ID] = d
	}
	views := make([]neighborView, len(ns))
	for i, n := range ns {
		views[i] = neighborView{LLDPNeighbor: n}
		if peerID := matchNeighborPeer(byHost, byName, n); peerID > 0 && peerID != deviceID {
			if d, ok := byID[peerID]; ok {
				views[i].PeerDeviceID = d.ID
				views[i].PeerDeviceName = d.Name
			}
		}
	}
	var updatedAt any
	if !snapAt.IsZero() {
		updatedAt = snapAt
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"device_id":  deviceID,
		"neighbors":  views,
		"updated_at": updatedAt,
	})
}

// handleListDevices 返回设备列表。
func (s *Server) handleListDevices(w http.ResponseWriter, r *http.Request) {
	devices, err := s.store.ListDevices(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list devices failed")
		return
	}
	// 分页（C-4）：?page=N&page_size=M 截取窗口，未传参全量返回（兼容）。
	devices, total := applyPageSlice(r, devices)
	if devices == nil {
		devices = []domain.Device{}
	}
	setPageHeaders(w, r, total)
	writeJSON(w, http.StatusOK, devices)
}

// handleCreateDevice 创建设备并触发采集重载。
func (s *Server) handleCreateDevice(w http.ResponseWriter, r *http.Request) {
	var p devicePayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if msg := p.validate(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	if p.Auth.Version == domain.SNMPVersion2c && p.Auth.Community == "" {
		writeError(w, http.StatusBadRequest, "auth.community is required")
		return
	}
	// 未手动选模板的 SNMP 设备：探测 sysObjectID 自动挂载模板（Zabbix LLD 式）。
	// host 设备（AgentID 非空）无 SNMP 采集不探测；探测失败/无匹配 → 不挂载，
	// 不阻塞创建（探测超时 3s，前端保存态可感知）
	templateIDs := p.TemplateIDs
	if len(templateIDs) == 0 && p.AgentID == nil {
		res := probeDevice(domain.Device{Host: p.Host, Port: p.Port, Auth: payloadAuth(&p)})
		if res.SysObjectID != "" {
			if tpls, err := s.store.ListTemplates(r.Context()); err == nil {
				// 全局宏供 sysobjectid_match 前缀的 {$宏} 引用展开（模板宏在匹配函数内覆盖同名全局宏）
				gm := make(map[string]string)
				if list, err := s.store.ListGlobalMacros(r.Context()); err == nil {
					for _, m := range list {
						gm[m.Name] = m.Value
					}
				}
				templateIDs = matchTemplatesBySysObjectID(tpls, res.SysObjectID, gm)
			}
		}
	}
	id, err := s.store.CreateDevice(r.Context(), storage.DeviceInput{
		Name:           p.Name,
		Host:           p.Host,
		Port:           p.Port,
		AgentID:        p.AgentID,
		GroupID:        p.GroupID,
		CardTemplateID: p.CardTemplateID,
		TemplateIDs:    templateIDs,
		Auth:           payloadAuth(&p),
		Macros:         p.Macros,
		CardAutoSize:   p.CardAutoSize,
		LLDPEnabled:    p.LLDPEnabled == nil || *p.LLDPEnabled,
	})
	if err != nil {
		slog.Error("create device failed", "err", err)
		writeError(w, http.StatusInternalServerError, "create device failed")
		return
	}
	s.agentCtl.Reload()
	s.store.LogOperation(r.Context(), s.currentUsername(r), "create", "device", strconv.FormatInt(id, 10), "created device "+p.Name, r.RemoteAddr)
	writeJSON(w, http.StatusCreated, map[string]int64{"id": id})
}

// handleUpdateDevice 更新设备。community 为空表示保留原值；
// v3 口令留空表示保持原值（校验在填充原值之后进行）。
func (s *Server) handleUpdateDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid device id")
		return
	}
	var p devicePayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// v3 口令留空 = 保持原值：先填充再校验，避免误报 "auth_pass is required"
	if p.Auth.Version == domain.SNMPVersion3 && p.Auth.V3.UserName != "" &&
		(p.Auth.V3.AuthPass == "" || p.Auth.V3.PrivPass == "") {
		existing, err := s.store.GetDevice(r.Context(), id)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "load device failed")
			return
		}
		// 仅当口令字段为空时从原记录填充（用户输入了新口令则以新值为准）
		if p.Auth.V3.AuthPass == "" && existing.Auth.V3.AuthPass != "" {
			p.Auth.V3.AuthPass = existing.Auth.V3.AuthPass
		}
		if p.Auth.V3.PrivPass == "" && existing.Auth.V3.PrivPass != "" {
			p.Auth.V3.PrivPass = existing.Auth.V3.PrivPass
		}
	}
	if msg := p.validate(); msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	// 编辑路径要求显式命名：名称为空会破坏设备标识，也不属于自动命名语义。
	if p.Name == "" {
		writeError(w, http.StatusBadRequest, "name is required")
		return
	}
	auth := payloadAuth(&p)
	if auth.Version == domain.SNMPVersion2c && auth.Community == "" {
		existing, err := s.store.GetDevice(r.Context(), id)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "load device failed")
			return
		}
		auth.Community = existing.Auth.Community
	}
	err = s.store.UpdateDevice(r.Context(), id, storage.DeviceInput{
		Name:           p.Name,
		Host:           p.Host,
		Port:           p.Port,
		AgentID:        p.AgentID,
		GroupID:        p.GroupID,
		CardTemplateID: p.CardTemplateID,
		TemplateIDs:    p.TemplateIDs,
		Auth:           auth,
		Macros:         p.Macros,
		CardAutoSize:   p.CardAutoSize,
		LLDPEnabled:    p.LLDPEnabled == nil || *p.LLDPEnabled,
	})
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "update device failed")
		return
	}
	// 模板变更善后（Zabbix 语义：模板取消链接 → 相关触发器不再评估，存量活跃问题
	// 直接关闭并归档历史，避免指标停更后问题悬空永不恢复）。
	if old, err := s.store.GetDevice(r.Context(), id); err == nil {
		newT := map[int64]bool{}
		for _, tid := range p.TemplateIDs {
			newT[tid] = true
		}
		var removed []int64
		for _, tid := range old.TemplateIDs {
			if !newT[tid] {
				removed = append(removed, tid)
			}
		}
		if len(removed) > 0 {
			if n, err := s.store.DeleteAlertEventsForTemplates(r.Context(), id, removed); err != nil {
				slog.Warn("server: delete alert records for removed templates failed", "device", id, "err", err)
			} else if n > 0 {
				slog.Info("server: deleted alert records for removed templates", "device", id, "templates", removed, "deleted", n)
			}
		}
	}
	s.agentCtl.Reload()
	s.store.LogOperation(r.Context(), s.currentUsername(r), "update", "device", strconv.FormatInt(id, 10), "updated device "+p.Name, r.RemoteAddr)
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteDevice 删除设备及其实时数据并触发采集重载。
func (s *Server) handleDeleteDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid device id")
		return
	}
	err = s.store.DeleteDevice(r.Context(), id)
	if errors.Is(err, storage.ErrNotFound) {
		writeError(w, http.StatusNotFound, "device not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "delete device failed")
		return
	}
	s.agentCtl.Reload()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// testResult 是连通性测试的响应。
type testResult struct {
	OK          bool   `json:"ok"`
	SysName     string `json:"sys_name,omitempty"`
	SysDescr    string `json:"sys_descr,omitempty"`
	SysObjectID string `json:"sys_object_id,omitempty"`
	Error       string `json:"error,omitempty"`
	LatencyMS   int64  `json:"latency_ms"`
}

// handleTestDevice 对设备做一次连通性探测（读取 sysName / sysDescr），
// 成功时同步设备状态为 available，前端刷新后状态徽章即时反映结果。
func (s *Server) handleTestDevice(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid device id")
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
	// 设备由远程 agent 采集时，测试请求通过 agent 执行（而非 hub 直连）。
	start := time.Now()
	var result testResult
	if device.AgentID != nil {
		resp, agentErr := s.agentHub.ProbeViaAgent(r.Context(), *device.AgentID, device.ID)
		if agentErr != nil {
			result = testResult{OK: false, Error: "agent 不可达: " + agentErr.Error(), LatencyMS: msSince(start)}
		} else {
			result = testResult{
				OK: resp.OK, LatencyMS: resp.LatencyMS,
				SysName: resp.SysName, SysDescr: resp.SysDescr, Error: resp.Error,
			}
		}
	} else {
		result = probeDevice(device)
	}
	if result.OK {
		now := time.Now()
		if err := s.store.SetDeviceRuntime(r.Context(), id, domain.DeviceAvailable, &now, ""); err != nil {
			slog.Warn("test: update device runtime failed", "device", id, "err", err)
		}
	}
	writeJSON(w, http.StatusOK, result)
}

// walk 行数上限：默认 500、最大 2000（防止整树遍历把设备/链路拖垮）。
const (
	walkLimitDefault = 500
	walkLimitMax     = 2000
)

// walkResponse 是 walk 端点的响应体（agent / hub 直连两路径统一形状）。
// 业务结果（含遍历失败）统一 200 + ok:false + error，与 handleTestDevice 一致。
type walkResponse struct {
	OK        bool            `json:"ok"`
	Rows      []proto.WalkRow `json:"rows"`
	Truncated bool            `json:"truncated"`
	LatencyMS int64           `json:"latency_ms"`
	Error     string          `json:"error,omitempty"`
}

// walkParams 是校验后的 walk 查询参数。
type walkParams struct {
	Root  string
	Limit int
}

// handleDeviceWalk 对设备做 GETBULK 子树遍历（F-14 Walk 浏览器）——
// 模板编制前的 OID 定位工具：查看指定子树的原始 OID / 类型 / 值。
// 远程 agent 采集的设备经 agent 执行（与 handleTestDevice 同路）。
// GET /api/devices/{id}/walk?root=1.3.6.1&limit=500
func (s *Server) handleDeviceWalk(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid device id")
		return
	}
	params, err := parseWalkParams(r.URL.Query())
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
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
	writeJSON(w, http.StatusOK, s.execDeviceWalk(r.Context(), device, params))
}

// execDeviceWalk 执行一次子树遍历：远程 agent 采集的设备经 agent 代为执行，
// 其余（含临时设备，AgentID 恒空）由 hub 直连。业务结果统一 200 + ok/error。
func (s *Server) execDeviceWalk(ctx context.Context, device domain.Device, params walkParams) walkResponse {
	start := time.Now()
	resp := walkResponse{OK: true}
	if device.AgentID != nil {
		wr, agentErr := s.agentHub.WalkViaAgent(ctx, *device.AgentID, device.ID, params.Root, params.Limit)
		switch {
		case agentErr != nil:
			resp = walkResponse{Error: "agent 不可达: " + agentErr.Error(), LatencyMS: msSince(start)}
		case wr.Error != "":
			resp = walkResponse{Error: wr.Error, LatencyMS: wr.LatencyMS}
		default:
			resp = walkResponse{OK: true, Rows: wr.Rows, Truncated: wr.Truncated, LatencyMS: wr.LatencyMS}
		}
	} else {
		client, dialErr := collector.Dial(collector.ClientConfig{
			Host: device.Host, Port: device.Port, Auth: device.Auth,
			Timeout: 3 * time.Second, Retries: 1, MaxRepetitions: 25,
		})
		if dialErr != nil {
			resp = walkResponse{Error: dialErr.Error(), LatencyMS: msSince(start)}
		} else {
			defer client.Close()
			rows, truncated, walkErr := client.WalkBrowse(params.Root, params.Limit)
			if walkErr != nil {
				resp = walkResponse{Error: walkErr.Error(), LatencyMS: msSince(start)}
			} else {
				resp = walkResponse{OK: true, Rows: rows, Truncated: truncated, LatencyMS: msSince(start)}
			}
		}
	}
	return resp
}

// discoverWalkPayload 是发现页 Walk 遍历（POST /api/discover/walk，F-14 迁入发现页）的
// 请求体：已添加设备传 device_id（agent/hub 直连同设备 walk 通路）；临时设备传
// host/port/auth 直接遍历（仅 hub 直连，不落库、不走 agent）。root/limit 语义与设备 walk 一致。
type discoverWalkPayload struct {
	DeviceID int64       `json:"device_id"`
	Host     string      `json:"host"`
	Port     int         `json:"port"`
	Auth     authPayload `json:"auth"`
	Root     string      `json:"root"`
	Limit    int         `json:"limit"`
}

// handleDiscoverWalk 发现页 Walk 遍历入口：device_id 与 host 二选一。
// 权限挂 discovery:manage（功能归属发现页）；对任意主机发起遍历的信任级别
// 与网段发现一致（内网网管工具，操作者即网络管理员）。
func (s *Server) handleDiscoverWalk(w http.ResponseWriter, r *http.Request) {
	var p discoverWalkPayload
	if err := jsonDecode(r, &p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	// root/limit 复用设备 walk 的解析与钳制（body 字段转 url.Values，0 值走缺省）
	q := url.Values{}
	if strings.TrimSpace(p.Root) != "" {
		q.Set("root", p.Root)
	}
	if p.Limit != 0 {
		q.Set("limit", strconv.Itoa(p.Limit))
	}
	params, err := parseWalkParams(q)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if p.DeviceID > 0 {
		device, err := s.store.GetDevice(r.Context(), p.DeviceID)
		if errors.Is(err, storage.ErrNotFound) {
			writeError(w, http.StatusNotFound, "device not found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "load device failed")
			return
		}
		writeJSON(w, http.StatusOK, s.execDeviceWalk(r.Context(), device, params))
		return
	}
	device, msg := adhocWalkDevice(&p)
	if msg != "" {
		writeError(w, http.StatusBadRequest, msg)
		return
	}
	writeJSON(w, http.StatusOK, s.execDeviceWalk(r.Context(), device, params))
}

// adhocWalkDevice 校验临时设备参数并构造仅用于本次遍历的 domain.Device（不落库）。
// 与创建设备不同：临时设备没有存量凭证可回退，v2c community 必填。
func adhocWalkDevice(p *discoverWalkPayload) (domain.Device, string) {
	if p.Host == "" {
		return domain.Device{}, "host is required"
	}
	if msg := p.Auth.validate(); msg != "" {
		return domain.Device{}, msg
	}
	if p.Auth.Version == domain.SNMPVersion2c && p.Auth.Community == "" {
		return domain.Device{}, "auth.community is required"
	}
	port := p.Port
	if port == 0 {
		port = 161
	}
	return domain.Device{
		Host: p.Host,
		Port: port,
		Auth: domain.SNMPAuth{Version: p.Auth.Version, Community: p.Auth.Community, V3: p.Auth.V3},
	}, ""
}

// parseWalkParams 解析并校验 walk 查询参数：
// root 默认 internet 子树 .1.3.6.1，须为合法数值 OID（归一化后点分整数）；
// limit 默认 500，钳制在 1..2000。
func parseWalkParams(q url.Values) (walkParams, error) {
	root := domain.NormalizeOID(strings.TrimSpace(q.Get("root")))
	if root == "" {
		root = ".1.3.6.1"
	}
	if !validNumericOID(root) {
		return walkParams{}, errors.New("root 不是合法的数值 OID")
	}
	limit := walkLimitDefault
	if s := strings.TrimSpace(q.Get("limit")); s != "" {
		n, err := strconv.Atoi(s)
		if err != nil || n < 1 || n > walkLimitMax {
			return walkParams{}, fmt.Errorf("limit 须在 1..%d", walkLimitMax)
		}
		limit = n
	}
	return walkParams{Root: root, Limit: limit}, nil
}

// validNumericOID 校验数值 OID：归一化后至少两段整数（RFC 2578 §7.1.3）。
func validNumericOID(oid string) bool {
	parts := strings.Split(strings.TrimPrefix(oid, "."), ".")
	if len(parts) < 2 {
		return false
	}
	for _, p := range parts {
		if p == "" {
			return false
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return false
			}
		}
	}
	return true
}

// payloadAuth 提取请求体中的认证配置。
func payloadAuth(p *devicePayload) domain.SNMPAuth {
	return domain.SNMPAuth{Version: p.Auth.Version, Community: p.Auth.Community, V3: p.Auth.V3}
}

// probeDevice 执行实际探测（读取 sysName / sysDescr / sysObjectID）。
func probeDevice(device domain.Device) testResult {
	start := time.Now()
	client, err := collector.Dial(collector.ClientConfig{
		Host:           device.Host,
		Port:           device.Port,
		Auth:           device.Auth,
		Timeout:        3 * time.Second,
		Retries:        1,
		MaxRepetitions: 10,
	})
	if err != nil {
		return testResult{OK: false, Error: err.Error(), LatencyMS: msSince(start)}
	}
	defer client.Close()

	result := testResult{OK: true, LatencyMS: msSince(start)}
	if entry, err := client.GetScalar(".1.3.6.1.2.1.1.5"); err == nil { // sysName
		result.SysName, _ = entry.Value.(string)
	}
	if entry, err := client.GetScalar(".1.3.6.1.2.1.1.1"); err == nil { // sysDescr
		result.SysDescr, _ = entry.Value.(string)
	}
	// sysObjectID（.1.3.6.1.2.1.1.2）：设备型号身份证（厂商企业 OID，固件烧死不可改），
	// 创建设备时按模板声明的 sysobjectid_match 前缀自动挂载（matchTemplatesBySysObjectID）
	if entry, err := client.GetScalar(".1.3.6.1.2.1.1.2"); err == nil {
		result.SysObjectID, _ = entry.Value.(string)
	}
	return result
}

// matchTemplatesBySysObjectID 按模板 YAML 声明的 sysobjectid_match 前缀匹配待挂载模板
// （纯函数，便于单测）。规则（Zabbix LLD 式自动挂载）：sysObjectID 命中某模板声明的
// 任一前缀 → 候选，返回全部命中模板（模板可多挂、组合语义，顺序无关）；
// sysObjectID 为空 → nil；解析失败 / 未声明匹配字段 / host 模板（kind=host，
// 由 agent 侧自动绑定）跳过。前缀支持 {$宏} 引用：全局宏 + 模板宏合并展开
// （模板宏覆盖全局同名宏，对齐采集编译优先级）；未知宏展开保持原文字面量，
// 与真实 sysObjectID（数字 OID）不可能前缀命中，即「引用了未定义宏 → 不挂载」。
func matchTemplatesBySysObjectID(templates []domain.Template, sysObjectID string, globalMacros map[string]string) []int64 {
	if sysObjectID == "" {
		return nil
	}
	var ids []int64
	for _, t := range templates {
		if t.Kind == "host" {
			continue
		}
		f, err := template.Parse(t.Yaml)
		if err != nil || len(f.SysObjectIDMatch) == 0 {
			continue
		}
		merged := make(map[string]string, len(globalMacros)+len(f.Macros))
		for k, v := range globalMacros {
			merged[k] = v
		}
		for k, v := range f.Macros {
			merged[k] = v
		}
		for _, prefix := range f.SysObjectIDMatch {
			p := strings.TrimSpace(template.ExpandMacros(prefix, merged))
			if p != "" && strings.HasPrefix(sysObjectID, p) {
				ids = append(ids, t.ID)
				break
			}
		}
	}
	return ids
}

func msSince(t time.Time) int64 {
	return time.Since(t).Milliseconds()
}

// handleProbeDevice 按表单载荷对尚未创建的设备做连通性探测（读取 sysName/sysDescr）。
// 供新建设备表单「获取名称」使用：只探测不落库，成功时返回 sys_name。
func (s *Server) handleProbeDevice(w http.ResponseWriter, r *http.Request) {
	var p devicePayload
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		writeError(w, http.StatusBadRequest, "invalid payload")
		return
	}
	if p.Host == "" {
		writeError(w, http.StatusBadRequest, "host is required")
		return
	}
	if p.Port == 0 {
		p.Port = 161
	}
	if p.Auth.Version == "" {
		p.Auth.Version = domain.SNMPVersion2c
	}
	result := probeDevice(domain.Device{Host: p.Host, Port: p.Port, Auth: payloadAuth(&p)})
	writeJSON(w, http.StatusOK, result)
}

// handleListTemplates 返回模板列表。
func (s *Server) handleListTemplates(w http.ResponseWriter, r *http.Request) {
	templates, err := s.store.ListTemplates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list templates failed")
		return
	}
	if templates == nil {
		templates = []domain.Template{}
	}
	writeJSON(w, http.StatusOK, templates)
}

// agentListView 是 agent 列表项：基础信息 + 所辖指标 raw 有效保存期范围
// （Agent 管理页展示数据生命周期；无设备/无计划的 agent 不输出该字段）。
type agentListView struct {
	storage.Agent
	RawMinDays *int `json:"raw_min_days,omitempty"`
	RawMaxDays *int `json:"raw_max_days,omitempty"`
}

// handleListAgents 返回 agent 列表（含所辖指标的 raw 保存期 min/max）。
func (s *Server) handleListAgents(w http.ResponseWriter, r *http.Request) {
	agents, err := s.store.ListAgents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list agents failed")
		return
	}
	if agents == nil {
		agents = []storage.Agent{}
	}
	retention := s.agentRetentionDays(r.Context(), agents)
	views := make([]agentListView, 0, len(agents))
	for _, a := range agents {
		v := agentListView{Agent: a}
		if mm, ok := retention[a.ID]; ok {
			v.RawMinDays, v.RawMaxDays = &mm.min, &mm.max
		}
		views = append(views, v)
	}
	// 分页（C-4）：?page=N&page_size=M 截取窗口，未传参全量返回（兼容）。
	views, total := applyPageSlice(r, views)
	setPageHeaders(w, r, total)
	writeJSON(w, http.StatusOK, views)
}

// agentRetentionDays 按设备→agent 归属汇总各 agent 名下指标的 raw 有效保存期（min/max）。
// PlansFn 未装配或加载失败时返回空表（列表照常返回，仅缺保留期字段）。
func (s *Server) agentRetentionDays(ctx context.Context, agents []storage.Agent) map[int64]struct {
	min, max int
} {
	out := map[int64]struct{ min, max int }{}
	if s.PlansFn == nil {
		return out
	}
	plans, err := s.PlansFn(ctx)
	if err != nil {
		s.logger.Warn("server: agent retention plans load failed", "err", err)
		return out
	}
	devices, err := s.store.ListDevices(ctx)
	if err != nil {
		return out
	}
	var builtinID int64
	for _, a := range agents {
		if a.Kind == "builtin" {
			builtinID = a.ID
		}
	}
	agentOf := func(deviceID int64) int64 {
		for _, d := range devices {
			if d.ID == deviceID {
				if d.AgentID != nil {
					return *d.AgentID
				}
				return builtinID // 未分配设备归内置 agent
			}
		}
		return builtinID
	}
	for _, p := range plans {
		agentID := agentOf(p.DeviceID)
		cur := out[agentID]
		for _, g := range p.Groups {
			for _, m := range g.Metrics {
				days := effectiveRawDays(m, s.Retention)
				if cur.min == 0 || days < cur.min {
					cur.min = days
				}
				if days > cur.max {
					cur.max = days
				}
			}
		}
		out[agentID] = cur
	}
	return out
}

// effectiveRawDays 返回指标 raw 有效保存天数（Zabbix override 语义：
// history_days 显式配置时生效，否则回退全局默认）。
func effectiveRawDays(m domain.MetricDef, cfg tsdb.RetentionConfig) int {
	if m.HistoryDays != nil && *m.HistoryDays > 0 {
		return *m.HistoryDays
	}
	return cfg.RawDays
}
