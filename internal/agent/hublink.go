package agent

// HubLink 是远程 agent 与 hub 之间的 WebSocket 连接管理：
// 认证（hello/token）、心跳、断线指数退避重连、采集计划接收与应用、
// 样本/状态/实例上行。计划由 hub 下发（设备与模板配置在 hub 维护）。
import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"go-mon/internal/collector"
	"go-mon/internal/discovery"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

const (
	agentHeartbeatInterval = 30 * time.Second
	sendQueueSize          = 1024
	maxReconnectBackoff    = 30 * time.Second
)

// HubLink 管理远程 agent 的连接与采集生命周期。
type HubLink struct {
	hubURL   string
	httpBase string // hub 的 HTTP 基址（ws→http 推导），用于自注册
	token    string
	version  string
	cfg      collector.RunnerConfig
	logger   *slog.Logger
	dialer   *websocket.Dialer

	mu        sync.RWMutex
	plans     []domain.CollectionPlan
	cur       string         // 当前已应用的计划版本
	validDevs map[int64]bool // hub 侧有效设备 ID（补传过滤已删除设备用）
	connected atomic.Bool
	currentWS *websocket.Conn // 当前活跃连接（writeHub 用）
	wsWriteMu sync.Mutex      // WebSocket 单写者约束：直发与写泵共用

	// 会话加密（hello 协商；nil=hub 未支持，明文兼容）
	writeCipher *proto.SessionCipher // c2s 方向（加密上行）
	readCipher  *proto.SessionCipher // 解下行

	upgrading atomic.Bool // 升级中互斥（F-8）：批量+手点并发时防重复下载/替换

	spool *Spool
	inner *Agent
	send  chan proto.Envelope

	// 主机自监控（Beszel 式）：hello 声明（hostname 非空 = 本地开关开启），
	// hub 按两级开关 + 页面配置下发 MsgHostCtl，hostCtlCh 供控制循环消费；
	// 旧版 hub 无 ctl 消息时以 Welcome.HostDeviceID 合成等效指令（隐性开启）。
	hostname      string
	hostSysInfo   *domain.HostSysInfo // 静态系统信息（发行版/内核/架构，hello 携带）
	hostMon       bool
	remoteAgentID atomic.Int64 // Welcome 带回的 agent id（样本归属/统计用）
	hostCtlCh     chan proto.HostCtl

	// 采集统计计数器（原子操作，heartbeat 周期读取并上报）
	startedAt       time.Time
	itemsCollected  atomic.Int64
	collectErrors   atomic.Int64
	valuesThisCycle atomic.Int64 // 本周期采集的值数（每 30s 重置）
	lastCollectAt   atomic.Int64 // 最近采集的 Unix 时间戳
}

// AttachSpool 启用本地断链缓冲（SQLite）：连接断开或上行队列满时消息落盘，
// 重连成功后自动补传。未启用时断链期间的消息按原策略丢弃。
func (l *HubLink) AttachSpool(s *Spool) {
	l.mu.Lock()
	l.spool = s
	l.mu.Unlock()
}

// spoolAdd 落盘一条消息（未启用缓冲则丢弃并告警）。
func (l *HubLink) spoolAdd(env proto.Envelope) {
	l.mu.RLock()
	s := l.spool
	l.mu.RUnlock()
	if s == nil {
		l.logger.Warn("agent: disconnected and spool disabled, message dropped", "type", env.Type)
		return
	}
	if err := s.Add(env); err != nil {
		l.logger.Warn("agent: spool add failed, message dropped", "type", env.Type, "err", err)
	}
}

// NewHubLink 构造远程 agent 连接。agentURL 形如 wss://host:8090/api/agent/ws。
func NewHubLink(agentURL, token, version string, cfg collector.RunnerConfig, logger *slog.Logger) *HubLink {
	if logger == nil {
		logger = slog.Default()
	}
	l := &HubLink{
		hubURL:    agentURL,
		httpBase:  httpBaseFromWS(agentURL),
		token:     token,
		version:   version,
		cfg:       cfg,
		logger:    logger,
		dialer:    websocket.DefaultDialer,
		send:      make(chan proto.Envelope, sendQueueSize),
		startedAt: time.Now(),
		hostCtlCh: make(chan proto.HostCtl, 4),
	}
	l.inner = New(l.currentPlans, l, cfg, logger)
	return l
}

// currentPlans 返回 hub 最近下发的采集计划。
func (l *HubLink) currentPlans(ctx context.Context) ([]domain.CollectionPlan, error) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.plans, nil
}

// RegisterSelf 以 hub 级注册令牌幂等注册本 agent（Beszel 式），
// 成功后以返回的 agent 专属令牌替换连接凭据。
func (l *HubLink) RegisterSelf(ctx context.Context, name, registrationToken, region string) error {
	body := map[string]string{
		"name":               name,
		"registration_token": registrationToken,
		"region":             region,
		"version":            l.version,
	}
	data, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, l.httpBase+"/api/agent/register", bytes.NewReader(data))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("register request: %w", err)
	}
	defer resp.Body.Close()
	var result struct {
		AgentID    int64  `json:"agent_id"`
		AgentToken string `json:"agent_token"`
		Error      string `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return fmt.Errorf("decode register response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("register failed: %s", result.Error)
	}
	l.mu.Lock()
	l.token = result.AgentToken
	l.mu.Unlock()
	l.logger.Info("agent: self-registered with hub", "name", name, "agent_id", result.AgentID)
	return nil
}

// httpBaseFromWS 从 WebSocket 地址推导 HTTP 基址。
func httpBaseFromWS(wsURL string) string {
	u, err := url.Parse(wsURL)
	if err != nil {
		return wsURL
	}
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	}
	u.Path = strings.TrimSuffix(u.Path, "/api/agent/ws")
	return u.String()
}

// handleTestRequest 在本地执行设备连通性探测（hub 转发的测试请求）。
func (l *HubLink) handleTestRequest(req proto.TestRequest) proto.TestResponse {
	l.mu.RLock()
	plans := l.plans
	l.mu.RUnlock()

	for _, plan := range plans {
		if plan.DeviceID != req.DeviceID {
			continue
		}
		start := time.Now()
		client, err := collector.Dial(collector.ClientConfig{
			Host: plan.Host, Port: plan.Port, Auth: plan.Auth,
			Timeout: l.cfg.Timeout, Retries: 1, MaxRepetitions: 10,
		})
		if err != nil {
			return proto.TestResponse{DeviceID: req.DeviceID, OK: false, Error: err.Error(), LatencyMS: time.Since(start).Milliseconds()}
		}
		defer client.Close()
		resp := proto.TestResponse{DeviceID: req.DeviceID, OK: true, LatencyMS: time.Since(start).Milliseconds()}
		if entry, err := client.GetScalar(".1.3.6.1.2.1.1.5"); err == nil {
			resp.SysName, _ = entry.Value.(string)
		}
		if entry, err := client.GetScalar(".1.3.6.1.2.1.1.1"); err == nil {
			resp.SysDescr, _ = entry.Value.(string)
		}
		return resp
	}
	return proto.TestResponse{DeviceID: req.DeviceID, OK: false, Error: "device not in local plan"}
}

// handleWalkRequest 执行 OID 子树遍历（F-14 Walk 浏览器）并回报结果。
// 经由 writeHub 异步回写（walk 可能耗时数十秒，调用方在独立 goroutine 中运行）。
func (l *HubLink) handleWalkRequest(req proto.WalkRequest) {
	resp := proto.WalkResponse{ReqID: req.ReqID, DeviceID: req.DeviceID}
	start := time.Now()

	l.mu.RLock()
	plans := l.plans
	l.mu.RUnlock()
	var plan *domain.CollectionPlan
	for i := range plans {
		if plans[i].DeviceID == req.DeviceID {
			plan = &plans[i]
			break
		}
	}
	if plan == nil {
		resp.Error = "device not in local plan"
		resp.LatencyMS = time.Since(start).Milliseconds()
		l.writeHub(proto.Envelope{Type: proto.MsgWalkResp, Data: mustJSON(resp)})
		return
	}

	client, err := collector.Dial(collector.ClientConfig{
		Host: plan.Host, Port: plan.Port, Auth: plan.Auth,
		Timeout: l.cfg.Timeout, Retries: 1, MaxRepetitions: 25,
	})
	if err != nil {
		resp.Error = err.Error()
		resp.LatencyMS = time.Since(start).Milliseconds()
		l.writeHub(proto.Envelope{Type: proto.MsgWalkResp, Data: mustJSON(resp)})
		return
	}
	defer client.Close()

	rows, truncated, walkErr := client.WalkBrowse(req.Root, req.Limit)
	resp.LatencyMS = time.Since(start).Milliseconds()
	if walkErr != nil {
		resp.Error = walkErr.Error()
	} else {
		resp.Rows, resp.Truncated = rows, truncated
	}
	l.writeHub(proto.Envelope{Type: proto.MsgWalkResp, Data: mustJSON(resp)})
}

// handleDiscoverRequest 异步执行网段发现：立即返回（进度经 MsgDiscoverProgress 上报），
// 完成后发送 MsgDiscoverResp。
// 在独立 goroutine 中运行——不阻塞读循环，让心跳等消息继续处理。
func (l *HubLink) handleDiscoverRequest(req proto.DiscoverRequest) {
	go func() {
		cfg := discovery.DefaultDiscoverConfig()
		cfg.TaskID = req.TaskID
		cfg.CIDR = req.CIDR
		if req.Community != "" {
			cfg.Community = req.Community
		}
		if req.Port > 0 {
			cfg.Port = req.Port
		}
		if req.TimeoutMS > 0 {
			cfg.Timeout = time.Duration(req.TimeoutMS) * time.Millisecond
		}
		cfg.ProgressFn = func(scanned, total, found int, devices []discovery.DiscoveredDevice) {
			// 转为 proto 格式并随进度上报（携带已发现设备，前端实时展示）
			var devs []proto.DiscoveredDevice
			for _, d := range devices {
				devs = append(devs, proto.DiscoveredDevice{
					IP: d.IP, SysName: d.SysName, SysDescr: d.SysDescr, SysObjectID: d.SysObjectID,
				})
			}
			l.writeHub(proto.Envelope{
				Type: proto.MsgDiscoverProgress,
				Data: mustJSON(proto.DiscoverProgress{
					TaskID: req.TaskID, Scanned: scanned, Total: total, Found: found,
					Devices: devs,
				}),
			})
		}

		// 兜底超时：单 IP 超时 × 总 IP 数 + 1 分钟余量（进度回调可推算总数）；
		// 最低 10 分钟，避免大网段被过早截断。
		budget := 10 * time.Minute
		if cfg.Timeout > 0 {
			if per := time.Duration(254) * cfg.Timeout; per > budget {
				budget = per + time.Minute
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), budget)
		defer cancel()
		devices, err := discovery.Discover(ctx, cfg)

		resp := proto.DiscoverResponse{TaskID: req.TaskID}
		if err == nil {
			for _, d := range devices {
				resp.Devices = append(resp.Devices, proto.DiscoveredDevice{
					IP: d.IP, SysName: d.SysName, SysDescr: d.SysDescr, SysObjectID: d.SysObjectID,
				})
			}
		}
		l.writeHub(proto.Envelope{Type: proto.MsgDiscoverResp, Data: mustJSON(resp)})
	}()
}

// writeHub 向当前 hub 连接写一条消息（尽力而为：无连接或写失败时丢弃）。
func (l *HubLink) writeHub(env proto.Envelope) {
	l.mu.RLock()
	ws := l.currentWS
	l.mu.RUnlock()
	if ws == nil {
		return
	}
	if err := l.writeJSON(ws, env); err != nil {
		l.logger.Warn("agent: write to hub failed", "type", env.Type, "err", err)
	}
}

// UseInsecureTLS 跳过 hub TLS 证书校验（自签名证书场景，显式启用）。
func (l *HubLink) UseInsecureTLS() {
	l.dialer.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // 由 -insecure 显式启用
}

// EnableHostMonitor 开启主机自监控：hello 携带 hostname 与静态系统信息，
// 使 hub 在两级开关允许时创建/复用 host 设备并下发 MsgHostCtl（经 HostCtl 消费）。
// sysInfo 为所在机器的发行版/内核/架构信息（hostmon.SysInfo 采集）。
func (l *HubLink) EnableHostMonitor(hostname string, sysInfo *domain.HostSysInfo) {
	l.mu.Lock()
	l.hostname, l.hostSysInfo = strings.TrimSpace(hostname), sysInfo
	l.hostMon = true
	l.mu.Unlock()
}

// HostCtlStream 返回主机控制消息的接收通道（main 的控制循环消费）。
// 连接断开重连后由下一轮 Welcome/初始 ctl 重新对齐。
func (l *HubLink) HostCtlStream() <-chan proto.HostCtl { return l.hostCtlCh }

// RemoteAgentID 返回认证后 hub 分配的 agent ID（0 = 尚未认证）。
func (l *HubLink) RemoteAgentID() int64 { return l.remoteAgentID.Load() }

// Start 阻塞运行连接循环直到 ctx 取消。
func (l *HubLink) Run(ctx context.Context) {
	collectCtx, cancel := context.WithCancel(context.Background())
	defer cancel()
	l.inner.Start(collectCtx)

	backoff := time.Second
	for {
		err := l.connectAndRun(ctx)
		if ctx.Err() != nil {
			return
		}
		l.logger.Warn("agent: hub connection lost, reconnecting", "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff *= 2
		if backoff > maxReconnectBackoff {
			backoff = maxReconnectBackoff
		}
	}
}

// connectAndRun 建立连接、认证并服务消息循环，直到出错或 ctx 取消。
// 成功运行超过 1 分钟后由 Run 重置退避。
func (l *HubLink) connectAndRun(ctx context.Context) error {
	started := time.Now()
	ws, _, err := l.dialer.Dial(l.hubURL, nil)
	if err != nil {
		return fmt.Errorf("dial hub: %w", err)
	}
	defer ws.Close()

	// 认证 + 会话加密协商：生成临时 X25519 密钥对，hello 携带公钥。
	// 先清空上一轮会话密钥（新连接新密钥，具备前向保密）。
	l.mu.Lock()
	l.readCipher, l.writeCipher = nil, nil
	l.mu.Unlock()
	pubB64, priv, cerr := proto.GenECDHKeyPair()
	if cerr != nil {
		return fmt.Errorf("gen ecdh keypair: %w", cerr)
	}
	hello := proto.Hello{Token: l.token, Version: l.version,
		// 能力声明：本版 agent 支持自升级（F-7），hub 据此前置校验升级指令。
		Capabilities: []string{"upgrade"},
		Crypto:       &proto.HelloCrypto{PubKey: pubB64, Algs: []string{proto.CryptoCapabilityAES256GCM}}}
	if l.hostMon {
		// 重连/重启都会带最新 sysinfo（内核升级等信息经此处对齐）。
		l.mu.Lock()
		sysInfo := l.hostSysInfo
		l.mu.Unlock()
		hello.Hostname, hello.OS, hello.SysInfo = l.hostname, runtime.GOOS, sysInfo
	}
	if err := ws.WriteJSON(proto.Envelope{Type: proto.MsgHello, Data: mustJSON(hello)}); err != nil {
		return fmt.Errorf("send hello: %w", err)
	}
	welcome, err := l.readEnvelope(ws, proto.MsgWelcome)
	if err != nil {
		return fmt.Errorf("await welcome: %w", err)
	}
	var w proto.Welcome
	// Welcome 解析失败视为协议错误：继续走会导致 AgentID=0 的"假认证成功"，必须断连重试。
	if err := jsonUnmarshal(welcome.Data, &w); err != nil {
		return fmt.Errorf("parse welcome: %w", err)
	}
	// 加密确认：hub 回公钥则派生双向密钥（方向与 hub 相反：agent 写=c2s、读=s2c）。
	l.mu.Lock()
	l.readCipher, l.writeCipher = nil, nil
	if w.Crypto != nil && w.Crypto.PubKey != "" && w.Crypto.Alg == proto.CryptoCapabilityAES256GCM {
		if wc, e2 := proto.NewSessionCipher(priv, w.Crypto.PubKey, l.token, "c2s"); e2 == nil {
			if rc, e3 := proto.NewSessionCipher(priv, w.Crypto.PubKey, l.token, "s2c"); e3 == nil {
				l.writeCipher, l.readCipher = wc, rc
			}
		}
	}
	encrypted := l.writeCipher != nil
	l.mu.Unlock()
	l.logger.Info("agent: authenticated with hub", "agent_id", w.AgentID, "encrypted", encrypted)
	if w.HostDeviceID > 0 {
		// 新版 hub 会显式下发初始 MsgHostCtl；此处合成等效指令兜底
		// （hub 未升级/未下发场景与 hub 完全升级到 agent 新版是先后不可控的）：
		// IntervalSec=0 表示由控制循环本地默认。
		l.pushHostCtl(proto.HostCtl{Enabled: true, DeviceID: w.HostDeviceID})
		l.logger.Info("agent: host monitor device assigned", "device", w.HostDeviceID)
	}

	// 运行期：读泵（当前 goroutine）、写泵、心跳。
	linkCtx, cancelLink := context.WithCancel(ctx)
	defer cancelLink()

	l.remoteAgentID.Store(w.AgentID)
	l.connected.Store(true)
	l.mu.Lock()
	l.currentWS = ws
	l.mu.Unlock()
	go l.writePump(ws, linkCtx)
	go l.heartbeat(ws, linkCtx)
	go l.replay(ws, linkCtx)

	for {
		env, err := l.readEnvelope(ws, "")
		if err != nil {
			if time.Since(started) > time.Minute {
				l.logger.Info("agent: connection was stable, resetting backoff")
			}
			return err
		}
		switch env.Type {
		case proto.MsgPlan:
			var payload proto.PlanPayload
			if err := jsonUnmarshal(env.Data, &payload); err != nil {
				continue
			}
			l.mu.Lock()
			changed := payload.Version != l.cur
			l.plans = payload.Plans
			l.cur = payload.Version
			if len(payload.ValidDeviceIDs) > 0 {
				l.validDevs = make(map[int64]bool, len(payload.ValidDeviceIDs))
				for _, id := range payload.ValidDeviceIDs {
					l.validDevs[id] = true
				}
			}
			l.mu.Unlock()
			if changed {
				l.logger.Info("agent: applying new plan", "version", payload.Version, "devices", len(payload.Plans))
				l.inner.Reload()
			}
			l.enqueue(proto.Envelope{Type: proto.MsgPlanAck, Data: mustJSON(proto.PlanAck{Version: payload.Version, At: time.Now()})})
		case proto.MsgPing:
			l.enqueue(proto.Envelope{Type: proto.MsgHeartbeat, Data: mustJSON(proto.Heartbeat{At: time.Now()})})
		case proto.MsgDiscoverReq:
			l.logger.Info("agent: received discover_req")
			var req proto.DiscoverRequest
			if err := jsonUnmarshal(env.Data, &req); err != nil {
				continue
			}
			l.handleDiscoverRequest(req)
		case proto.MsgTestReq:
			l.logger.Info("agent: received test_req")
			var req proto.TestRequest
			if err := jsonUnmarshal(env.Data, &req); err != nil {
				continue
			}
			resp := l.handleTestRequest(req)
			// 直接写 ws（在读循环里，不经过 send 队列）
			if err := l.writeJSON(ws, proto.Envelope{Type: proto.MsgTestResp, Data: mustJSON(resp)}); err != nil {
				l.logger.Warn("agent: test response write failed", "err", err)
				return err
			}
		case proto.MsgWalkReq: // F-14 Walk 浏览器：遍历可耗时数十秒，异步执行不阻塞读循环
			var req proto.WalkRequest
			if err := jsonUnmarshal(env.Data, &req); err != nil {
				continue
			}
			l.logger.Info("agent: received walk_req", "device", req.DeviceID, "root", req.Root)
			go l.handleWalkRequest(req)
		case proto.MsgHostCtl:
			var ctl proto.HostCtl
			if err := jsonUnmarshal(env.Data, &ctl); err != nil {
				l.logger.Warn("agent: bad host_ctl payload", "err", err)
				continue
			}
			l.pushHostCtl(ctl)
			if ctl.Enabled {
				l.logger.Info("agent: host monitor ON", "device", ctl.DeviceID, "interval", ctl.IntervalSec)
			} else {
				l.logger.Info("agent: host monitor OFF (agent hub)")
			}
		case proto.MsgUpgradeReq:
			var req proto.UpgradeRequest
			if err := jsonUnmarshal(env.Data, &req); err != nil {
				l.logger.Warn("agent: bad upgrade_req payload", "err", err)
				continue
			}
			// 异步执行（下载替换耗时，不阻塞读循环）；成败均回报 upgrade_ack。
			l.handleUpgradeRequest(req)
		}
	}
}

// pushHostCtl 投递控制消息（非阻塞，通道满丢弃旧值再入新值）。
// 仅在本地开关开启时投递——关闭时 host_ctl 一律忽略。
func (l *HubLink) pushHostCtl(ctl proto.HostCtl) {
	l.mu.RLock()
	localOff := !l.hostMon
	l.mu.RUnlock()
	if localOff {
		return
	}
	for {
		select {
		case l.hostCtlCh <- ctl:
			return
		default:
			select { // 丢弃最旧的排队指令，保证最新状态可达
			case <-l.hostCtlCh:
			default:
			}
		}
	}
}

// heartbeat 周期发送心跳（保持 hub 侧在线状态与 NAT 映射）+ 运行统计上报。
func (l *HubLink) heartbeat(ws *websocket.Conn, ctx context.Context) {
	ticker := time.NewTicker(agentHeartbeatInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			l.enqueue(proto.Envelope{Type: proto.MsgHeartbeat, Data: mustJSON(proto.Heartbeat{At: time.Now()})})
			l.sendStats()
		}
	}
}

// sendStats 组装并上报 agent 运行统计（类似 Zabbix proxy 统计信息）。
// 统计数据来自原子计数器 + runtime 内存信息 + 断链缓冲队列长度。
func (l *HubLink) sendStats() {
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	devices := 0
	seriesCount := 0
	l.mu.RLock()
	for _, p := range l.plans {
		devices++
		for _, g := range p.Groups {
			seriesCount += len(g.Metrics)
		}
	}
	l.mu.RUnlock()

	queueSize := 0
	spoolSizeKB := 0.0
	spoolEarliest := int64(0)
	l.mu.RLock()
	s := l.spool
	l.mu.RUnlock()
	if s != nil {
		queueSize = s.PendingCount()
		spoolSizeKB = float64(s.SizeBytes()) / 1024
		spoolEarliest = s.EarliestAt()
	}

	values := l.valuesThisCycle.Swap(0) // 取出本周期值数并重置
	uptime := int64(time.Since(l.startedAt).Seconds())

	stats := proto.StatsReport{
		DevicesMonitored: devices,
		SeriesCount:      seriesCount,
		ItemsCollected:   l.itemsCollected.Load(),
		ValuesPerSec:     float64(values) / agentHeartbeatInterval.Seconds(),
		QueueSize:        queueSize,
		SpoolSizeKB:      spoolSizeKB,
		SpoolEarliestAt:  spoolEarliest,
		MemAllocMB:       float64(mem.Alloc) / 1048576,
		Goroutines:       runtime.NumGoroutine(),
		CollectErrors:    l.collectErrors.Load(),
		LastCollectAt:    l.lastCollectAt.Load(),
		UptimeSec:        uptime,
	}
	l.enqueue(proto.Envelope{Type: proto.MsgStats, Data: mustJSON(stats)})
}

// writePump 从上行队列写 WebSocket，直到 ctx 取消或写失败。
// 断线退出时把队列残留落盘，保证已入队消息不丢。
func (l *HubLink) writePump(ws *websocket.Conn, ctx context.Context) {
	defer func() {
		l.connected.Store(false)
		l.mu.Lock()
		if l.currentWS == ws {
			l.currentWS = nil
		}
		l.mu.Unlock()
		for {
			select {
			case env := <-l.send:
				l.spoolAdd(env)
			default:
				return
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case env := <-l.send:
			if err := l.writeJSON(ws, env); err != nil {
				l.logger.Warn("agent: upload write failed", "err", err)
				return
			}
		}
	}
}

// envDeviceID 从落盘消息载荷提取 device_id（samples/realtime/instances 三类带设备归属）。
// 解析失败返回 0（视为有效，尽力而为补传）。
func envDeviceID(env proto.Envelope) int64 {
	switch env.Type {
	case proto.MsgSamples:
		var b proto.SampleBatch
		if jsonUnmarshal(env.Data, &b) == nil {
			return b.DeviceID
		}
	case proto.MsgRealtime:
		var u proto.RealtimeUpdate
		if jsonUnmarshal(env.Data, &u) == nil {
			return u.DeviceID
		}
	case proto.MsgInstances:
		var set proto.InstanceSet
		if jsonUnmarshal(env.Data, &set) == nil {
			return set.DeviceID
		}
	}
	return 0
}

// deviceValid 判断设备是否在 hub 下发的有效集合中（空集合 = 未下发，放行）。
func (l *HubLink) deviceValid(id int64) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	if len(l.validDevs) == 0 {
		return true
	}
	return l.validDevs[id]
}

// replay 把断链期间落盘的消息按序补传（写出到连接后才删除记录；
// 批间短暂停顿，避免突发流量冲击 hub）。
func (l *HubLink) replay(ws *websocket.Conn, ctx context.Context) {
	l.mu.RLock()
	s := l.spool
	l.mu.RUnlock()
	if s == nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}
		envs, ids, err := s.ReplayBatch()
		if err != nil || len(envs) == 0 {
			if err != nil {
				l.logger.Warn("agent: spool replay read failed", "err", err)
			}
			return
		}
		// 已删除设备的消息直接丢弃（不补传），其余写出
		staleIDs := make([]int64, 0)
		var sendIDs []int64
		sent := 0
		for i, env := range envs {
			if devID := envDeviceID(env); devID > 0 && !l.deviceValid(devID) {
				staleIDs = append(staleIDs, ids[i])
				continue
			}
			if err := l.writeJSON(ws, env); err != nil {
				return // 连接再次断开：未写出的记录保留，下次补传
			}
			sendIDs = append(sendIDs, ids[i])
			sent++
		}
		if len(staleIDs) > 0 {
			if err := s.DeleteBatch(staleIDs); err != nil {
				l.logger.Warn("agent: spool delete stale failed", "err", err)
			}
		}
		if len(sendIDs) > 0 {
			if err := s.DeleteBatch(sendIDs); err != nil {
				l.logger.Warn("agent: spool delete failed", "err", err)
				return
			}
		}
		l.logger.Info("agent: replayed spooled messages", "count", sent, "dropped_stale", len(staleIDs), "pending", s.PendingCount())
		time.Sleep(200 * time.Millisecond)
	}
}

// enqueue 上行入队：未连接或队列满时落盘（重连后补传）。
func (l *HubLink) enqueue(env proto.Envelope) {
	// mustJSON marshal 失败返回 nil 哨兵：丢弃该消息（不入 spool，避免毒丸反复重放）。
	if env.Data == nil {
		l.logger.Warn("agent: drop message with nil payload (marshal failed)", "type", env.Type)
		return
	}
	if !l.connected.Load() {
		l.spoolAdd(env)
		return
	}
	select {
	case l.send <- env:
	default:
		l.logger.Warn("agent: upload queue full, spooling message", "type", env.Type)
		l.spoolAdd(env)
	}
}

// writeJSON WebSocket 写（互斥：写泵与补传共用连接）。
func (l *HubLink) writeJSON(ws *websocket.Conn, env proto.Envelope) error {
	// mustJSON marshal 失败返回 nil 哨兵：拒发坏帧，由调用方记录错误。
	if env.Data == nil {
		return fmt.Errorf("agent: refuse to write nil payload (marshal failed)")
	}
	l.mu.RLock()
	wc := l.writeCipher
	l.mu.RUnlock()
	// 帧加密（启用时）：EncData=b64(nonce||ct)。hello 阶段 cipher 未协商，明文。
	if wc != nil && wc.Enabled() {
		if err := wc.SealEnvelope(&env); err != nil {
			return err
		}
	}
	l.wsWriteMu.Lock()
	defer l.wsWriteMu.Unlock()
	return ws.WriteJSON(env)
}

// readEnvelope 读取一条封套；expect 非空时校验类型。
func (l *HubLink) readEnvelope(ws *websocket.Conn, expect string) (proto.Envelope, error) {
	var env proto.Envelope
	if err := ws.ReadJSON(&env); err != nil {
		return env, err
	}
	// 帧解密（启用时）：解密失败即断连（防篡改/降级）。welcome 阶段 cipher 未协商，明文。
	l.mu.RLock()
	rc := l.readCipher
	l.mu.RUnlock()
	if env.Enc {
		if err := rc.OpenEnvelope(&env); err != nil {
			return env, fmt.Errorf("decrypt frame: %w", err)
		}
	}
	if expect != "" && env.Type != expect {
		return env, fmt.Errorf("unexpected message %q, want %q", env.Type, expect)
	}
	return env, nil
}

// ---- collector.Uploader 实现：上行消息进发送队列 ----

// SubmitSamples 提交批量时序样本。
func (l *HubLink) SubmitSamples(ctx context.Context, batch proto.SampleBatch) {
	n := int64(len(batch.Samples))
	l.itemsCollected.Add(n)
	l.valuesThisCycle.Add(n)
	l.lastCollectAt.Store(time.Now().Unix())
	l.enqueue(proto.Envelope{Type: proto.MsgSamples, Data: mustJSON(batch)})
}

// SubmitRealtime 提交设备状态与最新值。含错误时递增采集错误计数器。
func (l *HubLink) SubmitRealtime(ctx context.Context, update proto.RealtimeUpdate) {
	if update.LastError != "" {
		l.collectErrors.Add(1)
	}
	n := int64(len(update.Samples))
	l.itemsCollected.Add(n)
	l.valuesThisCycle.Add(n)
	l.lastCollectAt.Store(time.Now().Unix())
	l.enqueue(proto.Envelope{Type: proto.MsgRealtime, Data: mustJSON(update)})
}

// SubmitInstances 上报实例集合。
func (l *HubLink) SubmitInstances(ctx context.Context, set proto.InstanceSet) {
	l.enqueue(proto.Envelope{Type: proto.MsgInstances, Data: mustJSON(set)})
}

// SubmitNeighbors 上报 LLDP 邻居快照（整改 F-3）。
func (l *HubLink) SubmitNeighbors(ctx context.Context, report proto.NeighborsReport) {
	l.enqueue(proto.Envelope{Type: proto.MsgNeighbors, Data: mustJSON(report)})
}

// 编译期确认 HubLink 满足 Uploader 约定。
var _ collector.Uploader = (*HubLink)(nil)
