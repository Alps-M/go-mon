package server

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go-mon/internal/dist"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
	"go-mon/internal/storage"
	"go-mon/internal/version"
)

// agentHubConfig 是 hub 内置 agent 相关配置（注册密钥、二进制分发）。
type agentHubConfig struct {
	RegistrationToken string // hub 级注册密钥；为空表示禁用自注册
}

// handleAgentRegister 处理 agent 自注册（Beszel 式）：
// agent 启动时携带 hub 级注册密钥与名称调用本端点，幂等创建/更新
// agent 记录并签发 agent 专属令牌（随后用它建立 WebSocket）。
func (s *Server) handleAgentRegister(w http.ResponseWriter, r *http.Request) {
	if s.agentCfg.RegistrationToken == "" {
		writeError(w, http.StatusForbidden, "agent self-registration is disabled (set GOMON_AGENT_REGISTRATION_TOKEN on hub)")
		return
	}
	var p struct {
		Name              string `json:"name"`
		RegistrationToken string `json:"registration_token"`
		Region            string `json:"region"`
		Version           string `json:"version"`
	}
	if err := jsonDecode(r, &p); err != nil || p.Name == "" || p.RegistrationToken == "" {
		writeError(w, http.StatusBadRequest, "name and registration_token are required")
		return
	}
	// 恒时比较（审计 H-2）：防计时侧信道逐字节猜测。
	if subtle.ConstantTimeCompare([]byte(p.RegistrationToken), []byte(s.agentCfg.RegistrationToken)) != 1 {
		writeError(w, http.StatusUnauthorized, "invalid registration token")
		return
	}

	agentToken := newAgentToken()
	sum := sha256.Sum256([]byte(agentToken))
	addr := clientAddr(r)
	id, err := s.store.RegisterAgent(r.Context(), p.Name, p.Region, hex.EncodeToString(sum[:]), p.Version, addr)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "register agent failed")
		return
	}
	s.agentHub.BroadcastPlans()
	// Agent 自注册成功 → discovery 事件（对齐 Zabbix discovery event：
	// 自动注册类动作可据此通知值班）。
	if s.Discovery != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.Discovery.DispatchDiscoveryEvent(ctx, domain.DiscoveryEvent{
			Kind: "agent", Agent: p.Name, Devices: []string{"agent 自注册（区域 " + p.Region + "）"},
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agent_id": id, "agent_token": agentToken})
}

// handleRotateAgentToken 轮换远程 agent 令牌（旧令牌立即失效）。
func (s *Server) handleRotateAgentToken(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid agent id")
		return
	}
	agentToken := newAgentToken()
	sum := sha256.Sum256([]byte(agentToken))
	err = s.store.RotateAgentToken(r.Context(), id, hex.EncodeToString(sum[:]))
	switch {
	case errors.Is(err, storage.ErrNotFound):
		writeError(w, http.StatusNotFound, "agent not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "rotate token failed")
	default:
		writeJSON(w, http.StatusOK, map[string]string{"token": agentToken})
	}
}

// handleDownloadAgent 分发内嵌的 agent 二进制（构建时由 Makefile 注入）。
func (s *Server) handleDownloadAgent(w http.ResponseWriter, r *http.Request) {
	// 鉴权（审计 L-2）：携带有效注册 token（query ?token= 或 X-Agent-Token 头），
	// 或已登录会话（用户在 Web 页下载的场景）方可获取二进制，防匿名版本探测。
	token := r.URL.Query().Get("token")
	if token == "" {
		token = r.Header.Get("X-Agent-Token")
	}
	authorized := false
	if s.agentCfg.RegistrationToken != "" && token != "" &&
		subtle.ConstantTimeCompare([]byte(token), []byte(s.agentCfg.RegistrationToken)) == 1 {
		authorized = true
	}
	// 部署命令携带的 agent 接入 token 同样放行（哈希校验，恒时）。
	if !authorized && token != "" {
		sum := sha256.Sum256([]byte(token))
		if _, err := s.store.FindAgentByTokenHash(r.Context(), hex.EncodeToString(sum[:])); err == nil {
			authorized = true
		}
	}
	if !authorized {
		// 无注册密钥配置（自注册禁用）时退化为登录会话校验：cookie 会话有效即放行。
		if cookie, err := r.Cookie(sessionCookieName); err == nil {
			if _, ok := s.sessions.validate(r.Context(), cookie.Value, time.Now()); ok {
				authorized = true
			}
		}
	}
	if !authorized {
		writeError(w, http.StatusUnauthorized, "download requires agent registration token or login session")
		return
	}
	if !dist.AgentBinaryAvailable() {
		writeError(w, http.StatusNotFound, "agent binary is not bundled; build with make backend")
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", `attachment; filename="go-mon-agent"`)
	w.Header().Set("Content-Length", strconv.Itoa(len(dist.AgentBinary)))
	_, _ = w.Write(dist.AgentBinary)
}

// handleUpgradeAgent 向在线远程 agent 下发自升级指令（整改 F-7）：
// agent 下载 hub 当前分发二进制（与 hub 同批构建，版本一致）并原子替换自身，
// 成功后退出由进程管理器拉起。同步等待 agent 回报（60s 超时）以给出确定结果。
func (s *Server) handleUpgradeAgent(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(chiURLParam(r, "id"), 10, 64)
	if err != nil || id <= 0 {
		writeError(w, http.StatusBadRequest, "invalid agent id")
		return
	}
	// 前置校验 agent 能力声明（hello.Capabilities，F-7）：未声明 "upgrade" 的
	// 旧版 agent 收到 upgrade_req 只会静默忽略（hub 等 60s 超时）——立即给出
	// 明确错误并指引手动部署，而不是让用户干等。
	agents, err := s.store.ListAgents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询 agent 失败: "+err.Error())
		return
	}
	var target *storage.Agent
	for i := range agents {
		if agents[i].ID == id {
			target = &agents[i]
			break
		}
	}
	if target == nil {
		writeError(w, http.StatusNotFound, "agent 不存在")
		return
	}
	if target.Kind == "builtin" {
		writeError(w, http.StatusConflict, "内置 agent 与 hub 同进程，随 hub 一起升级，无需单独下发")
		return
	}
	if !strings.Contains(","+target.Capabilities+",", ",upgrade,") {
		writeError(w, http.StatusConflict,
			"该 agent 版本过旧（"+target.Version+"），未声明自升级能力，请手动下载新版二进制替换并重启一次；此后即可使用一键升级")
		return
	}
	ack, err := s.agentHub.RequestUpgrade(r.Context(), id, version.Version)
	switch {
	case err == nil:
		if !ack.OK {
			// 指令已送达但 agent 侧执行失败（下载/替换）：前端直接展示原因。
			writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": ack.Error})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "version": ack.Version})
	case strings.Contains(err.Error(), "upgrade already in progress"):
		writeError(w, http.StatusConflict, "该 agent 已有升级指令在执行中，请等待完成后再试")
	case strings.Contains(err.Error(), "is not connected"):
		writeError(w, http.StatusConflict, "agent 不在线，无法下发升级指令")
	case strings.Contains(err.Error(), "timeout"):
		writeError(w, http.StatusGatewayTimeout, "升级指令可能已送达，agent 未在超时内回报，请稍后刷新版本查看")
	default:
		writeError(w, http.StatusInternalServerError, err.Error())
	}
}

// upgradeBatchTimeout 是批量升级的整批等待上限：与单 agent upgradeAckTimeout
// （60s）对齐留 5s 汇总余量——并行下总时长 ≈ 最慢者，而非累加。
const upgradeBatchTimeout = 65 * time.Second

// upgradeAllRequest 是批量升级的可选请求体：ids 非空时仅升级指定 agent
// （不满足条件的进 skipped 并给出原因）；为空/缺省时升级全部候选
// （在线 + 已声明 upgrade 能力 + 版本落后于 hub 的远程 agent）。
type upgradeAllRequest struct {
	IDs []int64 `json:"ids,omitempty"`
}

// upgradeResultItem 是批量升级单 agent 的结果行。
type upgradeResultItem struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Error  string `json:"error,omitempty"`  // failed/skipped 携带原因
	Detail string `json:"detail,omitempty"` // skipped 的具体原因
}

// upgradeAllResponse 是批量升级汇总：upgraded 成功（ack ok）、failed 指令
// 下发/执行失败、skipped 不满足条件未下发。并行等待全部回报（最长约 65s）。
type upgradeAllResponse struct {
	Total    int                 `json:"total"`
	Upgraded []upgradeResultItem `json:"upgraded"`
	Failed   []upgradeResultItem `json:"failed"`
	Skipped  []upgradeResultItem `json:"skipped"`
}

// handleUpgradeAllAgent 批量下发自升级指令（F-8，面向较多 agent 的升级场景）：
// 候选 agent 并行执行（各自独立 65s 超时，总时长 ≈ 最慢者），单个失败不影响
// 其他。失败隔离 + 结果汇总，前端一次拿到全部明细。
func (s *Server) handleUpgradeAllAgent(w http.ResponseWriter, r *http.Request) {
	var req upgradeAllRequest
	if r.ContentLength > 0 {
		if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body: "+err.Error())
			return
		}
	}
	agents, err := s.store.ListAgents(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "查询 agent 失败: "+err.Error())
		return
	}

	specified := make(map[int64]bool, len(req.IDs))
	for _, id := range req.IDs {
		specified[id] = true
	}
	type candidate struct {
		id   int64
		name string
	}
	var candidates []candidate
	resp := upgradeAllResponse{}
	for i := range agents {
		a := &agents[i]
		if req.IDs != nil && !specified[a.ID] {
			continue
		}
		switch {
		case a.Kind == "builtin":
			if req.IDs != nil {
				resp.Skipped = append(resp.Skipped, upgradeResultItem{ID: a.ID, Name: a.Name, Detail: "内置 agent 随 hub 升级"})
			}
		case !strings.Contains(","+a.Capabilities+",", ",upgrade,"):
			if req.IDs != nil {
				resp.Skipped = append(resp.Skipped, upgradeResultItem{ID: a.ID, Name: a.Name, Detail: "未声明升级能力（版本过旧），需手动部署一次"})
			}
		case a.Status != "online":
			if req.IDs != nil {
				resp.Skipped = append(resp.Skipped, upgradeResultItem{ID: a.ID, Name: a.Name, Detail: "agent 离线"})
			}
		case a.Version == version.Version:
			// 未指定 ids 时版本一致的天然不在候选，静默跳过不进 skipped（避免噪音）
			if req.IDs != nil {
				resp.Skipped = append(resp.Skipped, upgradeResultItem{ID: a.ID, Name: a.Name, Detail: "版本已是最新"})
			}
		default:
			candidates = append(candidates, candidate{id: a.ID, name: a.Name})
		}
	}
	resp.Total = len(candidates)

	// 并行下发：每 agent 独立超时上下文，失败互不影响（goroutine + 汇总 channel）。
	type outcome struct {
		id   int64
		name string
		err  error
		ack  proto.UpgradeAck
	}
	outCh := make(chan outcome, len(candidates))
	batchCtx, cancel := context.WithTimeout(r.Context(), upgradeBatchTimeout)
	defer cancel()
	for _, c := range candidates {
		go func(id int64, name string) {
			ack, uerr := s.agentHub.RequestUpgrade(batchCtx, id, version.Version)
			outCh <- outcome{id: id, name: name, err: uerr, ack: ack}
		}(c.id, c.name)
	}
	for range candidates {
		o := <-outCh
		switch {
		case o.err == nil && o.ack.OK:
			resp.Upgraded = append(resp.Upgraded, upgradeResultItem{ID: o.id, Name: o.name})
		case o.err == nil:
			resp.Failed = append(resp.Failed, upgradeResultItem{ID: o.id, Name: o.name, Error: o.ack.Error})
		default:
			resp.Failed = append(resp.Failed, upgradeResultItem{ID: o.id, Name: o.name, Error: o.err.Error()})
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

// newAgentToken 生成 24 字节高熵接入令牌的十六进制表示。
func newAgentToken() string {
	raw := make([]byte, 24)
	if _, err := rand.Read(raw); err != nil {
		panic("server: generate agent token: " + err.Error())
	}
	return hex.EncodeToString(raw)
}

// clientAddr 提取对端地址（去掉端口；X-Forwarded-For 优先，反代场景）。
func clientAddr(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return xff
	}
	host := r.RemoteAddr
	if i := len(host) - 1; i >= 0 {
		for j := i; j >= 0; j-- {
			if host[j] == ':' {
				return host[:j]
			}
		}
	}
	return host
}
