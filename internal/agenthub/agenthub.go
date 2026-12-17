// Package agenthub 是 hub 侧的远程 agent 接入层：
// WebSocket 连接管理、令牌认证、心跳超时监测与采集计划下发。
// 消息协议见 internal/proto（JSON 封套）。
package agenthub

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/hostmon"
	"go-mon/internal/proto"
	"go-mon/internal/storage"
)

// PlansProvider 返回指定 agent 应执行的采集计划及其版本指纹。
type PlansProvider func(ctx context.Context, agentID int64) ([]domain.CollectionPlan, string, error)

// heartbeatInterval 与 staleAfter 必须配套：超过 staleAfter 未收到心跳即判离线。
const (
	heartbeatInterval = 30 * time.Second
	staleAfter        = 95 * time.Second
	writeTimeout      = 10 * time.Second
)

// Hub 管理全部远程 agent 的 WebSocket 连接。
type Hub struct {
	store  *storage.Store
	ingest collector.Uploader
	plans  PlansProvider
	logger *slog.Logger

	mu            sync.RWMutex
	conns         map[int64]*conn
	discoverTasks map[string]*DiscoverTask
	// upgradeQuiet 记录刚完成自升级的 agent（id → 静默截止时间）：升级后的
	// 退出重启是预期行为，窗口内的 disconnect / heartbeat_timeout 事件不再
	// 写日志（避免通知铃把计划内重启误报成「Agent 断链」）。状态标记照常。
	upgradeQuiet map[int64]time.Time
	// upgradeInFlight 是 per-agent 升级互斥（F-8）：同一 agent 同时只允许
	// 一条升级指令在等待回报，防重复下发抢占 pending 通道。
	upgradeInFlight map[int64]bool
}

// isUpgradeQuiet 返回该 agent 是否处于升级静默窗口内（窗口 90s：覆盖 ack 后
// 退出 + 进程管理器 RestartSec + 重连握手）。
func (h *Hub) isUpgradeQuiet(agentID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	deadline, ok := h.upgradeQuiet[agentID]
	return ok && time.Now().Before(deadline)
}

// markUpgradeQuiet 标记 agent 进入升级静默窗口。
func (h *Hub) markUpgradeQuiet(agentID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.upgradeQuiet == nil {
		h.upgradeQuiet = make(map[int64]time.Time)
	}
	h.upgradeQuiet[agentID] = time.Now().Add(90 * time.Second)
}

// upgradeInFlight 是 per-agent 升级互斥（F-8）：手点与批量并发时防止重复
// 下发抢占同一 pending 通道（第二个请求的 defer 会删掉第一个的等待通道，
// 造成第一个永远超时）。成功占用后必须调用 EndUpgrade 释放。
func (h *Hub) TryBeginUpgrade(agentID int64) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.upgradeInFlight == nil {
		h.upgradeInFlight = make(map[int64]bool)
	}
	if h.upgradeInFlight[agentID] {
		return false
	}
	h.upgradeInFlight[agentID] = true
	return true
}

// EndUpgrade 释放 agent 的升级互斥占用（与 TryBeginUpgrade 配对）。
func (h *Hub) EndUpgrade(agentID int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.upgradeInFlight, agentID)
}

// pkgLogger 供包级工具函数（mustJSON 等）使用，New 时注入实例 logger。
var pkgLogger = slog.Default()

// DiscoverTask 是一次发现任务的跟踪状态。任务在 hub 内存中保留直到被
// 清理（完成后 30 分钟），期间前端刷新页面可经 ListDiscoverTasks 恢复。
type DiscoverTask struct {
	TaskID   string
	AgentID  int64
	Target   string // 扫描目标 CIDR
	Scanned  int
	Total    int
	Found    int
	Done     bool
	Devices  []proto.DiscoveredDevice // 实时已发现设备（进度响应携带）
	Result   *proto.DiscoverResponse
	StartAt  time.Time // 任务创建时间
	Finished time.Time // 完成/取消时间
}

// discoverTaskRetention 是已完成任务在内存中的保留时长，
// 超过后的任务在下次列举时被清理。
const discoverTaskRetention = 30 * time.Minute

// discoverTaskMaxAge 是未完成任务的最大运行时长，超过后标记为超时完成，
// 保证任务不会因 agent 掉线等异常永久挂起。
const discoverTaskMaxAge = 30 * time.Minute

// New 构造 Hub。
func New(store *storage.Store, ingest collector.Uploader, plans PlansProvider, logger *slog.Logger) *Hub {
	if logger == nil {
		logger = slog.Default()
	}
	pkgLogger = logger
	return &Hub{
		store:         store,
		ingest:        ingest,
		plans:         plans,
		logger:        logger,
		conns:         map[int64]*conn{},
		discoverTasks: map[string]*DiscoverTask{},
	}
}

// conn 是单个 agent 的活跃连接。
type conn struct {
	agentID      int64
	name         string
	ws           *websocket.Conn
	send         chan []byte
	closeOnce    sync.Once
	done         chan struct{}
	pendingMu    sync.Mutex
	pendingTests map[string]chan any
	wsWriteMu    sync.Mutex // WebSocket 单写者约束：写泵与 ProbeViaAgent 共用
	// 会话加密（X25519+HKDF+AES-256-GCM，hello 协商；nil=旧 agent 明文兼容）
	readCipher  *proto.SessionCipher // c2s 方向（解 agent 上行）
	writeCipher *proto.SessionCipher // s2c 方向（加密 hub 下行）
}

// HandleWS 处理 agent 的 WebSocket 升级与完整生命周期。
// 认证在升级后的首条 hello 消息中完成（token 不进 URL）。
func (h *Hub) HandleWS(w http.ResponseWriter, r *http.Request) {
	// 显式 CheckOrigin（审计 L-1）：agent 互联为非浏览器客户端，Origin 可伪造且无意义，
	// 恒放行——认证由升级后首条 hello 的 token 承担（强于 Origin）。显式声明防上游默认行为变化。
	ws, err := (&websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 1024,
		CheckOrigin:     func(r *http.Request) bool { return true },
	}).Upgrade(w, r, nil)
	if err != nil {
		return
	}

	// 首条消息必须是 hello，10 秒内完成认证。
	var hubECDHPubB64 string
	_ = ws.SetReadDeadline(time.Now().Add(10 * time.Second))
	env, err := readEnvelope(ws)
	if err != nil || env.Type != proto.MsgHello {
		_ = ws.Close()
		return
	}
	var hello proto.Hello
	if err := json.Unmarshal(env.Data, &hello); err != nil || hello.Token == "" {
		_ = ws.Close()
		return
	}
	// 会话加密协商：agent 提供临时 X25519 公钥且声明 aes256gcm 时启用帧加密。
	// salt 绑定认证 token（HKDF），防中间人重放；旧 agent 无该字段走明文兼容。
	var readCipher, writeCipher *proto.SessionCipher
	if hello.Crypto != nil && hello.Crypto.PubKey != "" {
		for _, a := range hello.Crypto.Algs {
			if a != proto.CryptoCapabilityAES256GCM {
				continue
			}
			pub, priv, gerr := proto.GenECDHKeyPair()
			if gerr != nil {
				break
			}
			readCipher, gerr = proto.NewSessionCipher(priv, hello.Crypto.PubKey, hello.Token, "c2s")
			if gerr != nil {
				break
			}
			writeCipher, gerr = proto.NewSessionCipher(priv, hello.Crypto.PubKey, hello.Token, "s2c")
			if gerr != nil {
				break
			}
			_ = priv
			hubECDHPubB64 = pub
			break
		}
		if readCipher == nil || writeCipher == nil {
			h.logger.Warn("agenthub: crypto negotiation failed, falling back to plaintext")
			readCipher, writeCipher = nil, nil
		}
	}

	sum := sha256.Sum256([]byte(hello.Token))
	agent, err := h.store.FindAgentByTokenHash(r.Context(), hex.EncodeToString(sum[:]))
	if err != nil {
		h.logger.Warn("agenthub: agent authentication failed")
		writeEnvelope(ws, proto.Envelope{Type: proto.MsgWelcome, Data: mustJSON(map[string]string{"error": "authentication failed"})})
		_ = ws.Close()
		return
	}

	c := &conn{
		agentID:      agent.ID,
		name:         agent.Name,
		ws:           ws,
		send:         make(chan []byte, 256),
		done:         make(chan struct{}),
		pendingTests: make(map[string]chan any),
		readCipher:   readCipher,
		writeCipher:  writeCipher,
	}

	h.mu.Lock()
	if old, ok := h.conns[agent.ID]; ok {
		// 同一 agent 的新连接挤掉旧连接。
		h.mu.Unlock()
		old.closeOnce.Do(func() { close(old.done) })
		h.mu.Lock()
	}
	h.conns[agent.ID] = c
	h.mu.Unlock()

	if err := h.store.SetAgentOnline(r.Context(), agent.ID, hello.Version, strings.Join(hello.Capabilities, ",")); err != nil {
		h.logger.Warn("agenthub: mark online failed", "agent", agent.ID, "err", err)
	}
	if err := h.store.SetAgentAddr(r.Context(), agent.ID, clientAddr(r)); err != nil {
		h.logger.Warn("agenthub: record addr failed", "agent", agent.ID, "err", err)
	}
	h.logger.Info("agenthub: agent connected", "agent", agent.Name, "id", agent.ID)
	h.store.LogAgentEvent(r.Context(), agent.ID, agent.Name, "connect", "agent connected and authenticated")

	// 主机自监控（Beszel 式）：两级开关共同决定是否挂载 host 设备——
	// agent 本地开关（hello.Hostname 非空）∧ 页面开关（agents.host_monitor）。
	// 开启时确保 host 设备（内置 host-monitor 模板承载卡片/触发器）并回传 ID；
	// um随后立即下发一次初始 MsgHostCtl 作为 agent 侧启停的唯一事实来源。
	welcome := proto.Welcome{AgentID: agent.ID, Name: agent.Name}
	if readCipher != nil && writeCipher != nil {
		welcome.Crypto = &proto.WelcomeCrypto{PubKey: hubECDHPubB64, Alg: proto.CryptoCapabilityAES256GCM}
	}
	hostCtl := proto.HostCtl{Enabled: false}
	if ident := strings.TrimSpace(hello.Hostname); ident != "" && agent.HostMonitor {
		if hostDevID, err := h.store.EnsureHostDevice(r.Context(), agent.ID, ident, ident, hostmon.HostTemplateKey); err != nil {
			h.logger.Warn("agenthub: ensure host device failed", "agent", agent.ID, "err", err)
		} else {
			welcome.HostDeviceID = hostDevID
			hostCtl = proto.HostCtl{Enabled: true, DeviceID: hostDevID, IntervalSec: agent.HostIntervalSec}
			// 静态系统信息落库（主机信息面板数据源），重连时对齐内核/版本变更。
			sysInfo := hello.SysInfo
			if sysInfo == nil {
				sysInfo = &domain.HostSysInfo{OS: hello.OS, Hostname: ident}
			}
			if sysInfo.AgentVersion == "" {
				sysInfo.AgentVersion = hello.Version
			}
			if err := h.store.UpdateDeviceSysInfo(r.Context(), hostDevID, sysInfo); err != nil {
				h.logger.Warn("agenthub: update device sys_info failed", "agent", agent.ID, "device", hostDevID, "err", err)
			}
			osNote := ""
			if hello.OS != "" {
				osNote = " · OS " + hello.OS
			}
			h.store.LogAgentEvent(r.Context(), agent.ID, agent.Name, "host_ident",
				"host device ensured (device #"+fmt.Sprint(hostDevID)+", hostname "+ident+")"+osNote)
			h.logger.Info("agenthub: host device ensured", "agent", agent.Name, "device", hostDevID, "os", hello.OS)
		}
	} else if !agent.HostMonitor {
		// 页面开关关闭的重连：host 设备同步置 unknown（若存在），与 API 关闭路径一致。
		if err := h.store.SetHostDeviceStatus(r.Context(), agent.ID, domain.DeviceUnknown); err != nil {
			h.logger.Warn("agenthub: mark host device unknown failed", "agent", agent.ID, "err", err)
		}
	}

	if err := writeEnvelope(ws, proto.Envelope{Type: proto.MsgWelcome, Data: mustJSON(welcome)}); err != nil {
		h.disconnect(c)
		return
	}
	if err := h.sendPlans(c); err != nil {
		h.logger.Warn("agenthub: send plans failed", "agent", agent.ID, "err", err)
	} else {
		h.store.LogAgentEvent(context.Background(), agent.ID, agent.Name, "plan_sent", "initial plan dispatched")
	}
	// 初始主机控制指令（无论开关状态都发，agent 收到后按需启停 hostmon；
	// 本地开关关闭的 agent 会忽略该消息）。
	if err := h.sendEnvelope(c, proto.Envelope{Type: proto.MsgHostCtl, Data: mustJSON(hostCtl)}); err != nil {
		h.logger.Warn("agenthub: send initial host ctl failed", "agent", agent.ID, "err", err)
	}

	// 写泵：send 队列 → WebSocket。
	go h.writePump(c)

	defer h.disconnect(c)
	for {
		_ = ws.SetReadDeadline(time.Now().Add(staleAfter))
		env, err := readEnvelope(ws)
		if err != nil {
			h.logger.Info("agenthub: agent disconnected", "agent", agent.Name, "err", err)
			// 升级静默窗口内的断连是计划内重启（ack 后退出），不写 disconnect
			// 事件——通知铃不再把升级重启误报成「Agent 断链」。
			if !h.isUpgradeQuiet(agent.ID) {
				h.store.LogAgentEvent(context.Background(), agent.ID, agent.Name, "disconnect", "WebSocket connection closed")
			}
			return
		}
		// 帧解密（启用加密时）：解密失败即断连（防篡改/降级）。
		if env.Enc {
			if oerr := c.readCipher.OpenEnvelope(&env); oerr != nil {
				h.logger.Warn("agenthub: decrypt frame failed, closing", "agent", agent.Name, "err", oerr)
				return
			}
		}
		h.dispatch(c, env)
	}
}

// dispatch 路由 agent 上行消息。
func (h *Hub) dispatch(c *conn, env proto.Envelope) {
	ctx := context.Background()
	switch env.Type {
	case proto.MsgHeartbeat:
		var hb proto.Heartbeat
		if err := json.Unmarshal(env.Data, &hb); err == nil {
			if err := h.store.UpdateAgentHeartbeat(ctx, c.agentID); err != nil {
				h.logger.Warn("agenthub: heartbeat persist failed", "agent", c.agentID, "err", err)
			}
		}
	case proto.MsgStats:
		var stats proto.StatsReport
		if err := json.Unmarshal(env.Data, &stats); err == nil {
			if err := h.store.UpdateAgentStats(ctx, c.agentID,
				stats.SeriesCount, stats.ItemsCollected, stats.ValuesPerSec,
				stats.QueueSize, stats.MemAllocMB, stats.Goroutines,
				stats.CollectErrors, stats.LastCollectAt, stats.UptimeSec,
				stats.SpoolSizeKB, stats.SpoolEarliestAt); err != nil {
				h.logger.Warn("agenthub: agent stats persist failed", "agent", c.agentID, "err", err)
			}
		}
	case proto.MsgSamples:
		var batch proto.SampleBatch
		if err := json.Unmarshal(env.Data, &batch); err == nil {
			batch.AgentID = c.agentID
			h.ingest.SubmitSamples(ctx, batch)
		}
	case proto.MsgRealtime:
		var update proto.RealtimeUpdate
		if err := json.Unmarshal(env.Data, &update); err == nil {
			update.AgentID = c.agentID
			h.ingest.SubmitRealtime(ctx, update)
		}
	case proto.MsgInstances:
		var set proto.InstanceSet
		if err := json.Unmarshal(env.Data, &set); err == nil {
			set.AgentID = c.agentID
			h.ingest.SubmitInstances(ctx, set)
		}
	case proto.MsgNeighbors: // LLDP 邻居快照（整改 F-3）
		var report proto.NeighborsReport
		if err := json.Unmarshal(env.Data, &report); err == nil {
			report.AgentID = c.agentID
			h.ingest.SubmitNeighbors(ctx, report)
		}
	case proto.MsgPlanAck:
		var ack proto.PlanAck
		if err := json.Unmarshal(env.Data, &ack); err == nil {
			h.logger.Info("agenthub: plan applied", "agent", c.name, "version", ack.Version)
			h.store.LogAgentEvent(context.Background(), c.agentID, c.name, "plan_applied", "plan version "+ack.Version+" applied")
		}
	case proto.MsgTestResp:
		var resp proto.TestResponse
		if err := json.Unmarshal(env.Data, &resp); err == nil {
			c.pendingMu.Lock()
			key := fmt.Sprintf("%d", resp.DeviceID)
			ch, ok := c.pendingTests[key]
			if ok {
				delete(c.pendingTests, key)
			}
			c.pendingMu.Unlock()
			if ok {
				select {
				case ch <- resp:
				default:
				}
			}
		}
	case proto.MsgWalkResp: // F-14 Walk 浏览器：按 ReqID 解析等待中的 WalkViaAgent
		var resp proto.WalkResponse
		if err := json.Unmarshal(env.Data, &resp); err == nil {
			c.pendingMu.Lock()
			ch, ok := c.pendingTests[resp.ReqID]
			if ok {
				delete(c.pendingTests, resp.ReqID)
			}
			c.pendingMu.Unlock()
			if ok {
				select {
				case ch <- resp:
				default:
				}
			}
		}
	case proto.MsgDiscoverProgress:
		var prog proto.DiscoverProgress
		if err := json.Unmarshal(env.Data, &prog); err == nil {
			h.mu.Lock()
			if task, ok := h.discoverTasks[prog.TaskID]; ok {
				task.Scanned = prog.Scanned
				task.Total = prog.Total
				task.Found = prog.Found
				if prog.Devices != nil {
					task.Devices = prog.Devices
				}
			}
			h.mu.Unlock()
		}
	case proto.MsgDiscoverResp:
		var resp proto.DiscoverResponse
		if err := json.Unmarshal(env.Data, &resp); err == nil {
			h.mu.Lock()
			ch, ok := c.pendingTests["discover:"+resp.TaskID]
			if ok {
				delete(c.pendingTests, "discover:"+resp.TaskID)
			}
			if task, ok := h.discoverTasks[resp.TaskID]; ok {
				task.Done = true
				task.Result = &resp
				task.Finished = time.Now()
			}
			h.mu.Unlock()
			if ok {
				select {
				case ch <- resp:
				default:
				}
			}
		}
	case proto.MsgUpgradeAck:
		// 自升级回报（RequestUpgrade 同步等待）：resolve 固定 key "upgrade"。
		var ack proto.UpgradeAck
		if err := json.Unmarshal(env.Data, &ack); err == nil {
			c.pendingMu.Lock()
			ch, ok := c.pendingTests["upgrade"]
			if ok {
				delete(c.pendingTests, "upgrade")
			}
			c.pendingMu.Unlock()
			if ok {
				select {
				case ch <- ack:
				default:
				}
			}
			h.store.LogAgentEvent(context.Background(), c.agentID, c.name, "upgrade_ack",
				fmt.Sprintf("upgrade ack version=%s ok=%v err=%q", ack.Version, ack.OK, ack.Error))
		}
	default:
		h.logger.Warn("agenthub: unknown message type", "type", env.Type)
	}
}

// sendPlans 编译并下发指定 agent 的采集计划。
func (h *Hub) sendPlans(c *conn) error {
	plans, version, err := h.plans(context.Background(), c.agentID)
	if err != nil {
		return fmt.Errorf("agenthub: compile plans: %w", err)
	}
	// 有效设备 ID 集合：agent 补传断链缓冲时丢弃已删除设备的消息
	validIDs, err := h.store.ListDeviceIDs(context.Background())
	if err != nil {
		// 查询失败不阻断计划下发（尽力而为），但留痕：validIDs=nil 时 agent 将不丢弃任何缓存消息。
		pkgLogger.Warn("agenthub: list valid device ids failed (agent spool replay may include deleted devices)", "agent", c.agentID, "err", err)
		validIDs = nil
	}
	return h.sendEnvelope(c, proto.Envelope{Type: proto.MsgPlan, Data: mustJSON(proto.PlanPayload{
		Version:        version,
		Plans:          plans,
		ValidDeviceIDs: validIDs,
	})})
}

// BroadcastPlans 向全部在线 agent 重推采集计划（配置变更后调用）。
func (h *Hub) BroadcastPlans() {
	h.mu.RLock()
	conns := make([]*conn, 0, len(h.conns))
	for _, c := range h.conns {
		conns = append(conns, c)
	}
	h.mu.RUnlock()
	for _, c := range conns {
		if err := h.sendPlans(c); err != nil {
			h.logger.Warn("agenthub: broadcast plans failed", "agent", c.agentID, "err", err)
		}
	}
}

// ReapTimeouts 将心跳超时的 agent 标记为离线（后台定时调用）。
// WebSocket 断开由 HandleWS 即时处理，这里兜底网络半开的情况。
func (h *Hub) ReapTimeouts(ctx context.Context) {
	stale, err := h.store.ListStaleOnlineAgents(ctx, int(staleAfter.Seconds()))
	if err != nil {
		// 清理失败静默 return 会让离线 agent 长期显示在线，必须留痕。
		h.logger.Warn("agenthub: list stale online agents failed (reap skipped)", "err", err)
		return
	}
	for _, id := range stale {
		if err := h.store.SetAgentOffline(ctx, id); err != nil {
			h.logger.Warn("agenthub: reap offline failed", "agent", id, "err", err)
			continue
		}
		_ = h.store.SetAgentDevicesUnreachable(ctx, id)
		// 升级静默窗口内的心跳超时同样是计划内重启，不写事件（状态照常标记）。
		if !h.isUpgradeQuiet(id) {
			h.store.LogAgentEvent(ctx, id, "", "heartbeat_timeout", "heartbeat exceeded stale threshold")
		}
		h.logger.Info("agenthub: agent marked offline (heartbeat timeout)", "agent", id)
	}
}

// sendEnvelope 向 agent 推送一条消息（经写泵队列）。
func (h *Hub) sendEnvelope(c *conn, env proto.Envelope) error {
	// mustJSON marshal 失败返回 nil 哨兵：拒发并报错，避免下游收到 Data=null 的坏帧。
	if env.Data == nil {
		return fmt.Errorf("agenthub: refuse to send nil payload (marshal failed) to agent %d", c.agentID)
	}
	// 帧加密（启用加密时）：EncData=b64(nonce||ct)。
	if c.writeCipher != nil && c.writeCipher.Enabled() {
		if serr := c.writeCipher.SealEnvelope(&env); serr != nil {
			return serr
		}
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	select {
	case c.send <- data:
		return nil
	case <-time.After(writeTimeout):
		return fmt.Errorf("agenthub: send queue full for agent %d", c.agentID)
	case <-c.done:
		return fmt.Errorf("agenthub: agent %d disconnected", c.agentID)
	}
}

// writePump 从发送队列写 WebSocket。
// 写前持 wsWriteMu：与 ProbeViaAgent 等直写路径共用同一把锁，
// 满足 gorilla/websocket 单写者约束（并发写会导致帧交错/panic）。
func (h *Hub) writePump(c *conn) {
	for {
		select {
		case <-c.done:
			return
		case data := <-c.send:
			c.wsWriteMu.Lock()
			_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
			err := c.ws.WriteMessage(websocket.TextMessage, data)
			c.wsWriteMu.Unlock()
			if err != nil {
				h.disconnect(c)
				return
			}
		}
	}
}

// disconnect 摘除连接并标记离线（幂等）。
func (h *Hub) disconnect(c *conn) {
	c.closeOnce.Do(func() {
		close(c.done)
		h.mu.Lock()
		if h.conns[c.agentID] == c {
			delete(h.conns, c.agentID)
		}
		h.mu.Unlock()
		_ = h.store.SetAgentOffline(context.Background(), c.agentID)
		_ = h.store.SetAgentDevicesUnreachable(context.Background(), c.agentID)
		_ = c.ws.Close()
		h.logger.Info("agenthub: agent removed", "agent", c.name, "id", c.agentID)
	})
}

// clientAddr 提取对端 IP（X-Forwarded-For 优先，兼容反代）。
func clientAddr(r *http.Request) string {
	if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
		return xff
	}
	host := r.RemoteAddr
	for i := len(host) - 1; i >= 0; i-- {
		if host[i] == ':' {
			return host[:i]
		}
	}
	return host
}

// ProbeViaAgent 通过指定的 agent 执行设备连通性测试。
// 发送 test_req 给 agent，等待 test_resp（超时 10s）。
func (h *Hub) ProbeViaAgent(ctx context.Context, agentID, deviceID int64) (proto.TestResponse, error) {
	h.mu.RLock()
	c, ok := h.conns[agentID]
	h.mu.RUnlock()
	if !ok {
		return proto.TestResponse{}, fmt.Errorf("agent %d is not connected", agentID)
	}

	testID := fmt.Sprintf("%d", deviceID)
	ch := make(chan any, 1)
	c.pendingMu.Lock()
	c.pendingTests[testID] = ch
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pendingTests, testID)
		c.pendingMu.Unlock()
	}()

	req := proto.TestRequest{DeviceID: deviceID}
	data, _ := json.Marshal(proto.Envelope{Type: proto.MsgTestReq, Data: mustJSON(req)})
	// 直接写 ws（下行控制消息不走 send 队列，避免被数据流阻塞）
	h.logger.Info("agenthub: sending test_req", "agent", agentID, "device", deviceID, "conn_alive", c != nil)
	c.wsWriteMu.Lock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := c.ws.WriteMessage(websocket.TextMessage, data)
	c.wsWriteMu.Unlock()
	if err != nil {
		return proto.TestResponse{}, fmt.Errorf("agent %d write failed: %w", agentID, err)
	}

	select {
	case resp := <-ch:
		return resp.(proto.TestResponse), nil
	case <-time.After(10 * time.Second):
		return proto.TestResponse{}, fmt.Errorf("agent %d test timeout for device %d", agentID, deviceID)
	case <-ctx.Done():
		return proto.TestResponse{}, ctx.Err()
	}
}

// WalkViaAgent 让指定 agent 执行 OID 子树遍历（F-14 Walk 浏览器）。
// 请求以 ReqID（"walk:" 前缀）注册到 pendingTests，walk_resp 按 ReqID 匹配；
// 等待上限 60s——大子树慢设备上的遍历可达数十秒，远超 probe 的 10s。
func (h *Hub) WalkViaAgent(ctx context.Context, agentID, deviceID int64, root string, limit int) (proto.WalkResponse, error) {
	h.mu.RLock()
	c, ok := h.conns[agentID]
	h.mu.RUnlock()
	if !ok {
		return proto.WalkResponse{}, fmt.Errorf("agent %d is not connected", agentID)
	}

	reqID := fmt.Sprintf("walk:%d:%d", deviceID, time.Now().UnixNano())
	ch := make(chan any, 1)
	c.pendingMu.Lock()
	c.pendingTests[reqID] = ch
	c.pendingMu.Unlock()

	defer func() {
		c.pendingMu.Lock()
		delete(c.pendingTests, reqID)
		c.pendingMu.Unlock()
	}()

	req := proto.WalkRequest{ReqID: reqID, DeviceID: deviceID, Root: root, Limit: limit}
	data, _ := json.Marshal(proto.Envelope{Type: proto.MsgWalkReq, Data: mustJSON(req)})
	// 直接写 ws（与 test_req 同路：下行控制消息不走 send 队列）
	c.wsWriteMu.Lock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := c.ws.WriteMessage(websocket.TextMessage, data)
	c.wsWriteMu.Unlock()
	if err != nil {
		return proto.WalkResponse{}, fmt.Errorf("agent %d write failed: %w", agentID, err)
	}

	select {
	case resp := <-ch:
		return resp.(proto.WalkResponse), nil
	case <-time.After(60 * time.Second):
		return proto.WalkResponse{}, fmt.Errorf("agent %d walk timeout for device %d", agentID, deviceID)
	case <-ctx.Done():
		return proto.WalkResponse{}, ctx.Err()
	}
}

// IsAgentConnected 检查指定 agent 是否在线。
func (h *Hub) IsAgentConnected(agentID int64) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	_, ok := h.conns[agentID]
	return ok
}

// NotifyHostConfig 把 agent 页面“编辑”表单保存后的主机采集配置按 MsgHostCtl
// 推给该 agent 的在线连接：
//   - 开启：确保 host 设备存在（幂等，含首次绑定）后发送启动指令（间隔<=0 时
//     agent 沿用本地默认间隔）；
//   - 关闭：发送停止指令，并把 host 设备置 unknown（采集静止，阈值通道随之
//     恢复为非问题态；设备重开由 hostmon 首轮采集回 available）。
//
// agent 离线时是 no-op：重连握手后欢迎回传/初始 ctl 会按库里开关重新对齐。
func (h *Hub) NotifyHostConfig(ctx context.Context, agentID int64, hostMonitor bool, intervalSec int) {
	h.mu.RLock()
	c, ok := h.conns[agentID]
	h.mu.RUnlock()
	if !ok {
		h.logger.Debug("agenthub: host config update skipped, agent offline", "agent", agentID)
		return
	}
	ctl := proto.HostCtl{Enabled: false}
	if hostMonitor {
		devID, err := h.store.EnsureHostDevice(ctx, agentID, c.name, c.name, hostmon.HostTemplateKey)
		if err != nil {
			h.logger.Warn("agenthub: ensure host device failed", "agent", agentID, "err", err)
			return
		}
		ctl = proto.HostCtl{Enabled: true, DeviceID: devID, IntervalSec: intervalSec}
	} else if err := h.store.SetHostDeviceStatus(ctx, agentID, domain.DeviceUnknown); err != nil {
		h.logger.Warn("agenthub: mark host device unknown failed", "agent", agentID, "err", err)
	}
	if err := h.sendEnvelope(c, proto.Envelope{Type: proto.MsgHostCtl, Data: mustJSON(ctl)}); err != nil {
		h.logger.Warn("agenthub: send host ctl failed", "agent", agentID, "err", err)
		return
	}
	h.store.LogAgentEvent(context.Background(), agentID, c.name, "host_ctl",
		fmt.Sprintf("host monitor ctl sent (enabled=%v device=%d interval=%ds)", ctl.Enabled, ctl.DeviceID, ctl.IntervalSec))
}

// upgradeAckTimeout 等待 agent 自升级回报的超时：覆盖下载大二进制 + 慢链路余量。
const upgradeAckTimeout = 60 * time.Second

// RequestUpgrade 向指定在线 agent 下发自升级指令（整改 F-7）并同步等待回报。
// agent 收到后用自身 token 下载 hub 当前分发二进制、原子替换自身并退出
// （由进程管理器拉起）。返回回报内容：OK=false 时 Error 携带 agent 侧失败原因。
// per-agent 互斥（F-8）：同一 agent 已有升级在等待回报时立即拒绝，防两个
// 请求抢占同一 pending 通道（后者 defer 会删掉前者的等待通道）。
func (h *Hub) RequestUpgrade(ctx context.Context, agentID int64, version string) (proto.UpgradeAck, error) {
	if !h.TryBeginUpgrade(agentID) {
		return proto.UpgradeAck{}, fmt.Errorf("agent %d upgrade already in progress", agentID)
	}
	defer h.EndUpgrade(agentID)

	h.mu.RLock()
	c, ok := h.conns[agentID]
	h.mu.RUnlock()
	if !ok {
		return proto.UpgradeAck{}, fmt.Errorf("agent %d is not connected", agentID)
	}

	ch := make(chan any, 1)
	c.pendingMu.Lock()
	c.pendingTests["upgrade"] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pendingTests, "upgrade")
		c.pendingMu.Unlock()
	}()

	req := proto.UpgradeRequest{Version: version}
	// 下行控制消息直接写 ws（不走 send 队列，避免被数据流阻塞）
	h.logger.Info("agenthub: sending upgrade_req", "agent", agentID, "version", version)
	if err := h.sendEnvelope(c, proto.Envelope{Type: proto.MsgUpgradeReq, Data: mustJSON(req)}); err != nil {
		return proto.UpgradeAck{}, fmt.Errorf("agent %d write failed: %w", agentID, err)
	}

	h.store.LogAgentEvent(context.Background(), agentID, c.name, "upgrade_req",
		"upgrade instruction sent (target version "+version+")")

	select {
	case resp := <-ch:
		ack := resp.(proto.UpgradeAck)
		if ack.OK {
			// agent 即将退出重启：进入静默窗口，断链事件不再误报通知。
			h.markUpgradeQuiet(agentID)
		}
		return ack, nil
	case <-time.After(upgradeAckTimeout):
		return proto.UpgradeAck{}, fmt.Errorf("agent %d upgrade ack timeout (agent may be downloading, check later)", agentID)
	case <-ctx.Done():
		return proto.UpgradeAck{}, ctx.Err()
	}
}

// TrackDiscoverTask 注册任务跟踪（内置扫描用）。
func (h *Hub) TrackDiscoverTask(taskID, target string) {
	h.mu.Lock()
	h.discoverTasks[taskID] = &DiscoverTask{TaskID: taskID, Target: target, StartAt: time.Now()}
	h.mu.Unlock()
}

// UpdateDiscoverProgress 更新任务进度。
func (h *Hub) UpdateDiscoverProgress(taskID string, scanned, total, found int, devices []proto.DiscoveredDevice) {
	h.mu.Lock()
	if t, ok := h.discoverTasks[taskID]; ok {
		t.Scanned, t.Total, t.Found = scanned, total, found
		if devices != nil {
			t.Devices = devices
		}
	}
	h.mu.Unlock()
}

// CompleteDiscoverTask 标记任务完成并保存结果。
func (h *Hub) CompleteDiscoverTask(taskID string, result *proto.DiscoverResponse) {
	h.mu.Lock()
	if t, ok := h.discoverTasks[taskID]; ok {
		t.Done = true
		t.Result = result
		t.Finished = time.Now()
	}
	h.mu.Unlock()
}

// CancelDiscoverTask 标记任务取消（尽力而为）。
func (h *Hub) CancelDiscoverTask(taskID string) {
	h.mu.Lock()
	if t, ok := h.discoverTasks[taskID]; ok {
		t.Done = true
		t.Finished = time.Now()
	}
	h.mu.Unlock()
}

// DeleteDiscoverTask 从内存移除指定任务（前端主动删除已完成/无用的任务）。
func (h *Hub) DeleteDiscoverTask(taskID string) {
	h.mu.Lock()
	delete(h.discoverTasks, taskID)
	h.mu.Unlock()
}

// DeleteAllDiscoverTasks 清空全部发现任务（前端批量清理）。
func (h *Hub) DeleteAllDiscoverTasks() {
	h.mu.Lock()
	h.discoverTasks = map[string]*DiscoverTask{}
	h.mu.Unlock()
}

// timeoutStaleTasks 将运行超过 discoverTaskMaxAge 的任务标记为完成（超时），
// 并清理超过保留期的已完成任务。
func (h *Hub) timeoutStaleTasks() {
	now := time.Now()
	h.mu.Lock()
	for id, t := range h.discoverTasks {
		if !t.Done {
			if now.Sub(t.StartAt) > discoverTaskMaxAge {
				t.Done = true
				t.Finished = now
			}
			continue
		}
		if !t.Finished.IsZero() && now.Sub(t.Finished) > discoverTaskRetention {
			delete(h.discoverTasks, id)
		}
	}
	h.mu.Unlock()
}

// StartDiscoverViaAgent 向 agent 下发发现任务（异步：进度经 MsgDiscoverProgress 上报，结果经 MsgDiscoverResp）。
func (h *Hub) StartDiscoverViaAgent(ctx context.Context, agentID int64, req proto.DiscoverRequest) error {
	h.mu.RLock()
	c, ok := h.conns[agentID]
	h.mu.RUnlock()
	if !ok {
		return fmt.Errorf("agent %d is not connected", agentID)
	}
	h.mu.Lock()
	h.discoverTasks[req.TaskID] = &DiscoverTask{TaskID: req.TaskID, AgentID: agentID, Target: req.CIDR, StartAt: time.Now()}
	h.mu.Unlock()

	data, _ := json.Marshal(proto.Envelope{Type: proto.MsgDiscoverReq, Data: mustJSON(req)})
	c.wsWriteMu.Lock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := c.ws.WriteMessage(websocket.TextMessage, data)
	c.wsWriteMu.Unlock()
	if err != nil {
		h.mu.Lock()
		delete(h.discoverTasks, req.TaskID)
		h.mu.Unlock()
		return fmt.Errorf("agent %d write failed: %w", agentID, err)
	}
	return nil
}

// DiscoverViaAgent 通过指定的 agent 执行网段发现。
func (h *Hub) DiscoverViaAgent(ctx context.Context, agentID int64, req proto.DiscoverRequest) (proto.DiscoverResponse, error) {
	h.mu.RLock()
	c, ok := h.conns[agentID]
	h.mu.RUnlock()
	if !ok {
		return proto.DiscoverResponse{}, fmt.Errorf("agent %d is not connected", agentID)
	}

	ch := make(chan any, 1)
	taskID := req.TaskID
	c.pendingMu.Lock()
	c.pendingTests["discover:"+taskID] = ch
	c.pendingMu.Unlock()
	defer func() {
		c.pendingMu.Lock()
		delete(c.pendingTests, "discover:"+taskID)
		c.pendingMu.Unlock()
		h.mu.Lock()
		delete(h.discoverTasks, taskID)
		h.mu.Unlock()
	}()

	data, _ := json.Marshal(proto.Envelope{Type: proto.MsgDiscoverReq, Data: mustJSON(req)})
	c.wsWriteMu.Lock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	err := c.ws.WriteMessage(websocket.TextMessage, data)
	c.wsWriteMu.Unlock()
	if err != nil {
		return proto.DiscoverResponse{}, fmt.Errorf("agent %d write failed: %w", agentID, err)
	}

	select {
	case resp := <-ch:
		return resp.(proto.DiscoverResponse), nil
	case <-time.After(120 * time.Second):
		return proto.DiscoverResponse{}, fmt.Errorf("agent %d discover timeout", agentID)
	case <-ctx.Done():
		return proto.DiscoverResponse{}, ctx.Err()
	case <-c.done:
		return proto.DiscoverResponse{}, fmt.Errorf("agent %d disconnected", agentID)
	}
}

// GetDiscoverProgress 返回指定任务的进度（不存在返回 nil）。
func (h *Hub) GetDiscoverProgress(taskID string) *DiscoverTask {
	h.mu.RLock()
	defer h.mu.RUnlock()
	t := h.discoverTasks[taskID]
	if t == nil {
		return nil
	}
	cp := *t
	return &cp
}

// ListDiscoverTasks 返回全部发现任务（活跃+已完成未清理），并顺带
// 超时挂起任务、清理过期结果，前端刷新页面后据此恢复任务列表。
func (h *Hub) ListDiscoverTasks() []DiscoverTask {
	h.timeoutStaleTasks()
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make([]DiscoverTask, 0, len(h.discoverTasks))
	for _, t := range h.discoverTasks {
		cp := *t
		out = append(out, cp)
	}
	// 按创建时间倒序，最新任务在前。
	sort.Slice(out, func(i, j int) bool { return out[i].StartAt.After(out[j].StartAt) })
	return out
}

// readEnvelope 读取一条 JSON 封套。
func readEnvelope(ws *websocket.Conn) (proto.Envelope, error) {
	var env proto.Envelope
	if err := ws.ReadJSON(&env); err != nil {
		return env, err
	}
	return env, nil
}

// writeEnvelope 直接写一条 JSON 封套（仅认证阶段使用，之后走写泵）。
func writeEnvelope(ws *websocket.Conn, env proto.Envelope) error {
	// mustJSON marshal 失败返回 nil 哨兵：拒发坏帧。
	if env.Data == nil {
		return fmt.Errorf("agenthub: refuse to write nil payload (marshal failed)")
	}
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	_ = ws.SetWriteDeadline(time.Now().Add(writeTimeout))
	return ws.WriteMessage(websocket.TextMessage, data)
}

// mustJSON 序列化载荷。载荷字段均为基础类型，marshal 失败概率趋近于零；
// 降级为日志 + 返回 nil（sendEnvelope/writeEnvelope 对 nil 载荷拒发并报错），
// 而非 panic——hub 进程存活优先于单条消息。
func mustJSON(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		pkgLogger.Error("agenthub: marshal payload failed", "err", err)
		return nil
	}
	return data
}
