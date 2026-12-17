// Package server 提供 hub 的 HTTP 服务：REST API、SSE 实时推送、
// 前端静态资源与登录会话。
package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"go-mon/internal/agenthub"
	"go-mon/internal/alerting"
	"go-mon/internal/authz"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
	"go-mon/internal/storage"
	"go-mon/internal/tsdb"
)

// AgentController 是 server 对 agent 的最小依赖（避免全量耦合）。
type AgentController interface {
	Reload()
}

// AgentHubConfig 是远程 agent 接入的配置项。
type AgentHubConfig struct {
	// RegistrationToken 是 hub 级自注册密钥；为空表示禁用自注册。
	RegistrationToken string
	// DiscoveryProbeTimeoutMS 是网段发现单 IP 探测超时的全局默认值（毫秒）。
	DiscoveryProbeTimeoutMS int
}

// PlanBroadcaster 是向在线远程 agent 广播采集计划的能力。
type PlanBroadcaster interface {
	BroadcastPlans()
}

// AgentHubWS 是远程 agent WebSocket 端点的最小依赖。
type AgentHubWS interface {
	HandleWS(w http.ResponseWriter, r *http.Request)
	PlanBroadcaster
	ProbeViaAgent(ctx context.Context, agentID, deviceID int64) (proto.TestResponse, error)
	// WalkViaAgent 让在线 agent 执行 OID 子树遍历（F-14 Walk 浏览器）。
	WalkViaAgent(ctx context.Context, agentID, deviceID int64, root string, limit int) (proto.WalkResponse, error)
	// NotifyHostConfig 保存 agent 主机采集配置后向在线连接下发 MsgHostCtl。
	NotifyHostConfig(ctx context.Context, agentID int64, hostMonitor bool, intervalSec int)
	// RequestUpgrade 向在线 agent 下发自升级指令并等待回报（整改 F-7）。
	RequestUpgrade(ctx context.Context, agentID int64, version string) (proto.UpgradeAck, error)
	DiscoverViaAgent(ctx context.Context, agentID int64, req proto.DiscoverRequest) (proto.DiscoverResponse, error)
	StartDiscoverViaAgent(ctx context.Context, agentID int64, req proto.DiscoverRequest) error
	TrackDiscoverTask(taskID, target string)
	UpdateDiscoverProgress(taskID string, scanned, total, found int, devices []proto.DiscoveredDevice)
	CompleteDiscoverTask(taskID string, result *proto.DiscoverResponse)
	CancelDiscoverTask(taskID string)
	DeleteDiscoverTask(taskID string)
	DeleteAllDiscoverTasks()
	GetDiscoverProgress(taskID string) *agenthub.DiscoverTask
	ListDiscoverTasks() []agenthub.DiscoverTask
}

// reloadAll 组合控制器：配置变更时既重建内置 agent，又向在线远程 agent 广播新计划。
type reloadAll struct {
	inner AgentController
	hub   PlanBroadcaster
}

// DiscoveryNotifier 是自动发现事件分发能力（internal/alerting 引擎实现）。
type DiscoveryNotifier interface {
	DispatchDiscoveryEvent(ctx context.Context, ev domain.DiscoveryEvent)
}

// TriggerValidator 是触发器 dry-run 验证能力（internal/alerting 引擎实现）：
// 对表达式做一次纯计算并返回每实例的计算过程，不写事件状态。
type TriggerValidator interface {
	DebugEvaluateExpr(ctx context.Context, exprText, recoveryExpr string, deviceID int64) ([]alerting.TriggerDebugRow, error)
	// TriggerInputs 解析表达式引用并返回设备各实例的最新原始值快照（验证流程取值步）。
	TriggerInputs(ctx context.Context, exprText string, deviceID int64) ([]alerting.TriggerInputRef, []alerting.TriggerInputRow, error)
}

// ProblemCloser 是手动关闭告警问题的能力（internal/alerting 引擎实现，
// 对齐 Zabbix trigger "Allow manual close" + Monitoring→Problems→Close）。
type ProblemCloser interface {
	CloseProblem(ctx context.Context, ruleID int64, seriesKey string) error
}

// discoverHookHub 包装 AgentHubWS：发现任务完成且发现设备非空时触发
// discovery 事件（自动发现动作的事件源，对齐 Zabbix discovery event）。
type discoverHookHub struct {
	AgentHubWS
	srv *Server
}

func (h *discoverHookHub) CompleteDiscoverTask(taskID string, result *proto.DiscoverResponse) {
	h.AgentHubWS.CompleteDiscoverTask(taskID, result)
	if h.srv == nil || result == nil || len(result.Devices) == 0 {
		return
	}
	t := h.srv.agentHub.GetDiscoverProgress(taskID) // 完成后仍可读取任务元信息
	if t == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	h.srv.notifyDiscovery(ctx, t.Target, t.AgentID, result.Devices)
}

// notifyDiscovery 组装 DiscoveryEvent 并分发（未装配告警引擎时静默）。
func (s *Server) notifyDiscovery(ctx context.Context, target string, agentID int64, devices []proto.DiscoveredDevice) {
	if s.Discovery == nil || len(devices) == 0 {
		return
	}
	ev := domain.DiscoveryEvent{Kind: "devices", Target: target, Agent: s.agentNameByID(ctx, agentID)}
	for _, d := range devices {
		name := d.SysName
		if name == "" {
			name = d.IP
		}
		ev.Devices = append(ev.Devices, fmt.Sprintf("%s (%s)", name, d.IP))
	}
	s.Discovery.DispatchDiscoveryEvent(ctx, ev)
}

// agentNameByID 解析 agent 名称用于发现事件展示（越界/未知给占位名）。
func (s *Server) agentNameByID(ctx context.Context, id int64) string {
	if id <= 0 {
		return "hub 内置"
	}
	agents, err := s.store.ListAgents(ctx)
	if err == nil {
		for _, a := range agents {
			if a.ID == id {
				return a.Name
			}
		}
	}
	return fmt.Sprintf("agent #%d", id)
}

func (c reloadAll) Reload() {
	c.hub.BroadcastPlans()
	c.inner.Reload()
}

// Server 聚合 hub 的 HTTP 依赖。
type Server struct {
	store    *storage.Store
	tsdb     *tsdb.Store
	ingest   *Ingest
	agentCtl AgentController
	agentHub AgentHubWS
	agentCfg AgentHubConfig
	sse      *SSEHub
	webFS    fs.FS
	logger   *slog.Logger
	sessions *sessionManager
	loginLim *loginLimiter

	// metricsToken 是 Prometheus /metrics 的 Bearer 访问令牌（F-9，
	// GOMON_METRICS_TOKEN）；未配置时端点整体 404（视同不存在）。
	metricsToken string

	// trustedProxies 可信反向代理网段（GOMON_TRUSTED_PROXIES）：配置后才采用
	// X-Forwarded-For 还原真实来源（登录限流/审计按真实 IP 计），默认不信任任何代理。
	trustedProxies []*net.IPNet

	// uaCache 授权快照缓存（整改 C-2）：requireAuth 每请求的 UA/scope 查询降频。
	uaCache *userAccessCache

	// Discovery 是自动发现事件分发器（告警引擎实现 DispatchDiscoveryEvent），
	// 由 main 装配赋值；未装配时发现事件静默忽略。
	Discovery DiscoveryNotifier

	// TriggerValidate 是触发器验证（dry-run 计算）能力（告警引擎实现）。
	TriggerValidate TriggerValidator

	// ProblemClose 是"手动关闭告警问题"的能力（告警引擎实现 CloseProblem），
	// 由 main 装配赋值；未装配时手动关闭接口返回 501。
	ProblemClose ProblemCloser

	// Retention 是数据保留策略，由 main 装配后赋值，
	// 经 /api/retention 提供给前端展示指标有效保存时长。
	Retention tsdb.RetentionConfig

	// PlansFn 提供全量采集计划（main 复用 housekeeper 的 allPlansProvider），
	// 供 agent 列表按设备归属汇总 raw 有效保存期；未装配时跳过该展示。
	PlansFn tsdb.PlansProvider

	// AgentAddr 是 agent 互联监听地址（如 ":8091"），由 main 装配后赋值；
	// /api/health 解析出端口下发给前端，用于拼装一键部署命令。
	AgentAddr   string
	ExternalURL string // 对外访问地址（告警消息图表链接），GOMON_EXTERNAL_URL
}

// New 构造 Server。webFS 为前端构建产物根目录（可为 nil，仅 API 模式）。
func New(store *storage.Store, tsdbStore *tsdb.Store, ingest *Ingest,
	agentCtl AgentController, agentHub AgentHubWS, agentCfg AgentHubConfig, webFS fs.FS, logger *slog.Logger) (*Server, error) {
	if logger == nil {
		logger = slog.Default()
	}
	sessions, err := newSessionManager(store)
	if err != nil {
		return nil, err
	}
	s := &Server{
		store:    store,
		tsdb:     tsdbStore,
		ingest:   ingest,
		agentHub: agentHub,
		agentCfg: agentCfg,
		sse:      NewSSEHub(),
		webFS:    webFS,
		logger:   logger,
		sessions: sessions,
		loginLim: newLoginLimiter(),
		uaCache:  newUserAccessCache(),
	}
	// 可信代理网段：未配置时 X-Forwarded-For 一律不采信（防伪造绕过登录限流）。
	s.trustedProxies = ParseTrustedProxies(os.Getenv("GOMON_TRUSTED_PROXIES"))
	if len(s.trustedProxies) > 0 {
		logger.Info("server: trusted proxies configured", "cidrs", os.Getenv("GOMON_TRUSTED_PROXIES"))
	}
	// Prometheus /metrics 令牌（F-9）：配置后才启用端点（Bearer 鉴权）。
	s.metricsToken = os.Getenv("GOMON_METRICS_TOKEN")
	if s.metricsToken != "" {
		logger.Info("server: prometheus /metrics enabled (bearer auth)")
	}
	// 发现任务完成钩子：包一层 agentHub，完成且发现设备非空时触发 discovery 事件。
	s.agentCtl = reloadAll{inner: agentCtl, hub: &discoverHookHub{AgentHubWS: agentHub, srv: s}}
	return s, nil
}

// Handler 装配全部路由与中间件。
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// X-Forwarded-For 仅在配置了可信代理网段时采信（realip.go），默认直连即真实地址。
	if len(s.trustedProxies) > 0 {
		r.Use(trustedRealIP(s.trustedProxies))
	}
	r.Use(recoverLogger(s.logger))
	// API 响应禁止缓存：GET 数据接口的响应可能被浏览器启发式缓存，
	// 导致"新部署后页面数据不刷新/为空"的诡异现象。
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/api/") {
				w.Header().Set("Cache-Control", "no-store")
			}
			next.ServeHTTP(w, req)
		})
	})

	// agent 接入端点已整体迁移至 agent 互联端口（AgentHandler / GOMON_AGENT_HTTP_ADDR），
	// 管理端口不再承载任何 agent 流量。保留 tombstone 路由显式 404，
	// 避免未注册路径落入 SPA fallback 返回 HTML 造成 agent 误接排查困难。
	r.Post("/api/agent/register", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "agent endpoints moved to the agent port (GOMON_AGENT_HTTP_ADDR)")
	})
	r.Get("/api/agent/ws", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "agent endpoints moved to the agent port (GOMON_AGENT_HTTP_ADDR)")
	})
	r.Get("/download/agent", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "agent endpoints moved to the agent port (GOMON_AGENT_HTTP_ADDR)")
	})

	// 安装向导 tombstone（setup-wizard）：安装完成热初始化后向导 API 整体下线，
	// 显式 404 防止落入 SPA fallback 返回 HTML 200——前端以 JSON 404 判定安装完成。
	r.Get("/api/setup/status", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "setup already completed")
	})
	r.Post("/api/setup/test", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "setup already completed")
	})
	r.Post("/api/setup/install", func(w http.ResponseWriter, _ *http.Request) {
		writeError(w, http.StatusNotFound, "setup already completed")
	})

	// Prometheus 指标导出（F-9）：Bearer 令牌鉴权，独立于登录会话与 CSRF
	// （供抓取器访问）；令牌未配置时端点整体 404。
	r.Get("/metrics", s.handlePromMetrics)

	r.Post("/api/auth/login", s.handleLogin)
	r.Get("/api/health", func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]string{"status": "ok"}
		// agent 互联端口仅对登录会话下发（审计 L-3：匿名隐藏内部拓扑；
		// 前端登录后经 auth.check() 后的请求拼装一键部署命令）。
		if port := portFromAddr(s.AgentAddr); port != "" {
			if cookie, err := r.Cookie(sessionCookieName); err == nil {
				if _, ok := s.sessions.validate(r.Context(), cookie.Value, time.Now()); ok {
					resp["agent_ws_port"] = port
				}
			}
		}
		writeJSON(w, http.StatusOK, resp)
	})
	r.Group(func(r chi.Router) {
		r.Use(s.requireAuth)
		// CSRF 防护（审计 M-1）：写方法须携带 X-Requested-With: go-mon
		// （前端 api 层统一注入；登录/登出在组外不受影响）。
		r.Use(requireCSRFHeader)
		// 免权限点：会话自身操作
		r.Post("/api/auth/logout", s.handleLogout)
		r.Post("/api/auth/password", s.handlePassword)
		r.Get("/api/auth/me", s.handleMe)
		// 构建版本信息（需登录——版本号不对匿名暴露，防版本探测；前端顶栏徽标展示，
		// 与 agent 上报的 version 同源比对是 F-7 自升级的基础）。
		r.Get("/api/version", s.handleVersion)

		// ---- devices（read：查看；manage：增删改/测试/导入导出）----
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices", s.handleListDevices)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/cards", s.handleDevicesCards)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}", s.handleGetDevice)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/neighbors", s.handleDeviceNeighbors)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/cards", s.handleDeviceCards)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/card-layout", s.handleGetCardLayout)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/card-layout/default", s.handleGetDefaultCardLayout)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/series", s.handleListSeries)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/metrics", s.handleQueryMetrics)
		r.With(authz.RequirePerm("devices:read")).Post("/api/devices/{id}/metrics/query", s.handleQueryMetricsBatch)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/uptime", s.handleDeviceUptime)
		r.With(authz.RequirePerm("devices:read")).Get("/api/devices/{id}/walk", s.handleDeviceWalk)
		r.With(authz.RequirePerm("devices:manage")).Post("/api/devices", s.handleCreateDevice)
		r.With(authz.RequirePerm("devices:manage")).Put("/api/devices/{id}/card-layout", s.handleSaveCardLayout)
		r.With(authz.RequirePerm("devices:manage")).Put("/api/devices/{id}/card-layout/default", s.handleSaveDefaultCardLayout)
		r.With(authz.RequirePerm("devices:manage")).Post("/api/devices/{id}/test", s.handleTestDevice)
		r.With(authz.RequirePerm("devices:manage")).Post("/api/devices/probe", s.handleProbeDevice)
		r.With(authz.RequirePerm("devices:manage")).Post("/api/export", s.handleExportData)
		r.With(authz.RequirePerm("devices:manage")).Post("/api/import", s.handleImportData)
		r.With(authz.RequirePerm("devices:manage")).Put("/api/devices/{id}", s.handleUpdateDevice)
		r.With(authz.RequirePerm("devices:manage")).Delete("/api/devices/{id}", s.handleDeleteDevice)

		// ---- 最新数据（跨设备实时采集值，查看权限与设备一致） ----
		r.With(authz.RequirePerm("devices:read")).Get("/api/latest-data/groups", s.handleLatestGroups)
		r.With(authz.RequirePerm("devices:read")).Get("/api/latest-data", s.handleLatestData)
		// 采集异常登记（指标持续静默），最新数据页统一警示横幅数据源。
		r.With(authz.RequirePerm("devices:read")).Get("/api/collection-issues", s.handleListCollectionIssues)

		// ---- groups ----
		r.With(authz.RequirePerm("groups:read")).Get("/api/groups", s.handleListGroups)
		r.With(authz.RequirePerm("groups:manage")).Post("/api/groups", s.handleCreateGroup)
		r.With(authz.RequirePerm("groups:manage")).Put("/api/groups/{id}", s.handleUpdateGroup)
		r.With(authz.RequirePerm("groups:manage")).Delete("/api/groups/{id}", s.handleDeleteGroup)

		// ---- card-templates（归入 templates 能力域）----
		r.With(authz.RequirePerm("templates:read")).Get("/api/card-templates", s.handleListCardTemplates)
		r.With(authz.RequirePerm("templates:manage")).Post("/api/card-templates", s.handleCreateCardTemplate)
		r.With(authz.RequirePerm("templates:manage")).Put("/api/card-templates/{id}", s.handleUpdateCardTemplate)
		r.With(authz.RequirePerm("templates:manage")).Delete("/api/card-templates/{id}", s.handleDeleteCardTemplate)

		// ---- templates（含模板触发器）----
		r.With(authz.RequirePerm("templates:read")).Get("/api/templates", s.handleListTemplates)
		r.With(authz.RequirePerm("templates:read")).Get("/api/templates/{id}", s.handleGetTemplate)
		r.With(authz.RequirePerm("templates:manage")).Post("/api/templates", s.handleCreateTemplate)
		r.With(authz.RequirePerm("templates:manage")).Post("/api/templates/{id}/copy", s.handleCopyTemplate)
		r.With(authz.RequirePerm("templates:read")).Post("/api/templates/{id}/triggers/validate", s.handleValidateTemplateTrigger)
		r.With(authz.RequirePerm("templates:read")).Post("/api/templates/{id}/triggers/inputs", s.handleTemplateTriggerInputs)
		r.With(authz.RequirePerm("templates:manage")).Put("/api/templates/{id}", s.handleUpdateTemplate)
		r.With(authz.RequirePerm("templates:manage")).Delete("/api/templates/{id}", s.handleDeleteTemplate)
		// 模板分享包（F-15）：按 ids 导出 / 导入（冲突默认跳过，overwrite=true 覆盖）
		r.With(authz.RequirePerm("templates:read")).Get("/api/templates/export", s.handleExportTemplates)
		r.With(authz.RequirePerm("templates:manage")).Post("/api/templates/import", s.handleImportTemplates)

		// ---- settings ----
		r.With(authz.RequirePerm("settings:manage")).Get("/api/retention", s.handleGetRetention)
		r.With(authz.RequirePerm("settings:manage")).Put("/api/retention", s.handleUpdateRetention)
		// 全局 LLDP 邻居采集开关（与设备级 devices.lldp_enabled 两级联动）
		r.With(authz.RequirePerm("settings:manage")).Get("/api/settings/lldp", s.handleGetLLDPSetting)
		r.With(authz.RequirePerm("settings:manage")).Put("/api/settings/lldp", s.handleUpdateLLDPSetting)

		// ---- agents ----
		r.With(authz.RequirePerm("agents:read")).Get("/api/agents", s.handleListAgents)
		r.With(authz.RequirePerm("agents:manage")).Post("/api/agents", s.handleCreateAgent)
		r.With(authz.RequirePerm("agents:manage")).Post("/api/agents/{id}/rotate", s.handleRotateAgentToken)
		// 自升级（F-7）：下发指令并同步等待回报（最长 60s）。
		r.With(authz.RequirePerm("agents:manage")).Post("/api/agents/upgrade-all", s.handleUpgradeAllAgent) // F-8 批量升级（并行+汇总）
		r.With(authz.RequirePerm("agents:manage")).Post("/api/agents/{id}/upgrade", s.handleUpgradeAgent)
		r.With(authz.RequirePerm("agents:manage")).Put("/api/agents/{id}", s.handleUpdateAgent)
		r.With(authz.RequirePerm("agents:manage")).Delete("/api/agents/{id}", s.handleDeleteAgent)

		// ---- dashboard 总览 ----
		r.With(authz.RequirePerm("devices:read")).Get("/api/dashboard", s.handleDashboard)
		// 总览页自定义布局：per-user 偏好，能看总览即可保存自己的布局
		r.With(authz.RequirePerm("devices:read")).Get("/api/dashboard/layout", s.handleGetDashboardLayout)
		r.With(authz.RequirePerm("devices:read")).Put("/api/dashboard/layout", s.handleSaveDashboardLayout)
		// 多大屏管理：列表/新建/重命名/删除（布局本体经 layout 接口 ?screen=<id> 读写）
		r.With(authz.RequirePerm("devices:read")).Get("/api/dashboard/screens", s.handleListDashboardScreens)
		r.With(authz.RequirePerm("devices:read")).Post("/api/dashboard/screens", s.handleCreateDashboardScreen)
		r.With(authz.RequirePerm("devices:read")).Put("/api/dashboard/screens/{id}", s.handleRenameDashboardScreen)
		r.With(authz.RequirePerm("devices:read")).Delete("/api/dashboard/screens/{id}", s.handleDeleteDashboardScreen)
		r.With(authz.RequirePerm("devices:read")).Get("/api/reports/availability", s.handleAvailability)

		// ---- alerts ----
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/rules", s.handleListAlertRules)
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/active", s.handleListActiveAlerts)
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/history", s.handleListAlertHistory)
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/history/count", s.handleHistoryCount)
		// 图表告警事件标记（F-1 annotations）：按设备+时间窗查相交事件
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/annotations", s.handleAlertAnnotations)
		r.With(authz.RequirePerm("alerts:manage")).Delete("/api/alerts/history/{id}", s.handleDeleteAlertHistory)
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/channels", s.handleListAlertChannels)
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/actions", s.handleListAlertActions)
		r.With(authz.RequirePerm("alerts:read")).Get("/api/alerts/maintenances", s.handleListMaintenances)
		r.With(authz.RequirePerm("alerts:manage")).Post("/api/alerts/events/{id}/close", s.handleCloseAlertEvent)
		r.With(authz.RequirePerm("alerts:manage")).Post("/api/alerts/events/{id}/ack", s.handleAckAlertEvent)
		r.With(authz.RequirePerm("alerts:manage")).Post("/api/alerts/maintenances", s.handleCreateMaintenance)
		r.With(authz.RequirePerm("alerts:manage")).Delete("/api/alerts/maintenances/{id}", s.handleDeleteMaintenance)
		r.With(authz.RequirePerm("alerts:manage")).Post("/api/alerts/channels", s.handleCreateAlertChannel)
		r.With(authz.RequirePerm("alerts:manage")).Put("/api/alerts/channels/{id}", s.handleUpdateAlertChannel)
		r.With(authz.RequirePerm("alerts:manage")).Delete("/api/alerts/channels/{id}", s.handleDeleteAlertChannel)
		r.With(authz.RequirePerm("alerts:manage")).Post("/api/alerts/channels/{id}/test", s.handleTestAlertChannel)
		r.With(authz.RequirePerm("alerts:manage")).Post("/api/alerts/actions", s.handleCreateAlertAction)
		r.With(authz.RequirePerm("alerts:manage")).Put("/api/alerts/actions/{id}", s.handleUpdateAlertAction)
		r.With(authz.RequirePerm("alerts:manage")).Delete("/api/alerts/actions/{id}", s.handleDeleteAlertAction)

		// ---- reports ----
		r.With(authz.RequirePerm("reports:send")).Get("/api/devices/{id}/report/preview", s.handleDeviceReportPreview)
		r.With(authz.RequirePerm("reports:send")).Post("/api/devices/{id}/report", s.handleDeviceReportSend)
		r.With(authz.RequirePerm("reports:send")).Post("/api/report/send", s.handleReportSend)
		r.With(authz.RequirePerm("reports:send")).Get("/api/report/logs", s.handleListReportLogs)
		// ---- 定时报表（调度器在 main 启动，到点经 report/send 同链路发送） ----
		r.With(authz.RequirePerm("reports:send")).Get("/api/report/schedules", s.handleListReportSchedules)
		r.With(authz.RequirePerm("reports:send")).Post("/api/report/schedules", s.handleCreateReportSchedule)
		r.With(authz.RequirePerm("reports:send")).Put("/api/report/schedules/{id}", s.handleUpdateReportSchedule)
		r.With(authz.RequirePerm("reports:send")).Delete("/api/report/schedules/{id}", s.handleDeleteReportSchedule)
		r.With(authz.RequirePerm("reports:send")).Post("/api/report/schedules/{id}/run", s.handleRunReportSchedule)

		// ---- macros ----
		r.With(authz.RequirePerm("macros:read")).Get("/api/global-macros", s.handleListGlobalMacros)
		r.With(authz.RequirePerm("macros:manage")).Post("/api/global-macros", s.handleUpsertGlobalMacro)
		r.With(authz.RequirePerm("macros:manage")).Delete("/api/global-macros/{name}", s.handleDeleteGlobalMacro)
		r.With(authz.RequirePerm("macros:read")).Get("/api/global-transforms", s.handleListGlobalTransforms)
		r.With(authz.RequirePerm("macros:manage")).Post("/api/global-transforms", s.handleUpsertGlobalTransform)
		r.With(authz.RequirePerm("macros:manage")).Delete("/api/global-transforms/{name}", s.handleDeleteGlobalTransform)
		r.With(authz.RequirePerm("macros:read")).Get("/api/global-regexes", s.handleListGlobalRegexes)
		r.With(authz.RequirePerm("macros:manage")).Post("/api/global-regexes", s.handleUpsertGlobalRegex)
		r.With(authz.RequirePerm("macros:manage")).Delete("/api/global-regexes/{name}", s.handleDeleteGlobalRegex)

		// ---- logs ----
		r.With(authz.RequirePerm("logs:read")).Get("/api/logs", s.handleQueryLogs)
		r.With(authz.RequirePerm("logs:read")).Get("/api/notifications/logs", s.handleListNotificationLogs)

		// ---- 多拓扑图（Zabbix Map / Cacti Weathermap 模式：图→元素(固定坐标+图标)→连线(线上指标)）----
		r.With(authz.RequirePerm("topology:read")).Get("/api/topology/maps", s.handleListTopoMaps)
		r.With(authz.RequirePerm("topology:manage")).Post("/api/topology/maps", s.handleCreateTopoMap)
		r.With(authz.RequirePerm("topology:manage")).Put("/api/topology/maps/{id}", s.handleUpdateTopoMap)
		r.With(authz.RequirePerm("topology:manage")).Delete("/api/topology/maps/{id}", s.handleDeleteTopoMap)
		r.With(authz.RequirePerm("topology:read")).Get("/api/topology/maps/{id}/graph", s.handleGetTopoGraph)
		r.With(authz.RequirePerm("topology:manage")).Post("/api/topology/maps/{id}/nodes", s.handleCreateTopoNode)
		r.With(authz.RequirePerm("topology:manage")).Put("/api/topology/nodes/{id}", s.handleUpdateTopoNode)
		r.With(authz.RequirePerm("topology:manage")).Delete("/api/topology/nodes/{id}", s.handleDeleteTopoNode)
		r.With(authz.RequirePerm("topology:manage")).Post("/api/topology/maps/{id}/links", s.handleCreateTopoLink)
		r.With(authz.RequirePerm("topology:manage")).Post("/api/topology/maps/{id}/links/auto", s.handleAutoTopoLinks)
		r.With(authz.RequirePerm("topology:manage")).Put("/api/topology/links/{id}", s.handleUpdateTopoLink)
		r.With(authz.RequirePerm("topology:manage")).Delete("/api/topology/links/{id}", s.handleDeleteTopoLink)
		r.With(authz.RequirePerm("topology:read")).Get("/api/topology/icons", s.handleListTopoIcons)
		r.With(authz.RequirePerm("topology:manage")).Post("/api/topology/icons", s.handleCreateTopoIcon)
		r.With(authz.RequirePerm("topology:manage")).Put("/api/topology/icons/{id}", s.handleUpdateTopoIcon)
		r.With(authz.RequirePerm("topology:manage")).Delete("/api/topology/icons/{id}", s.handleDeleteTopoIcon)

		// ---- notifications read-state（登录即可，个人状态）----
		r.Get("/api/notifications/read-state", s.handleGetNotifReadState)
		r.Post("/api/notifications/read-state", s.handleSetNotifReadState)

		// ---- discovery ----
		r.With(authz.RequirePerm("discovery:manage")).Post("/api/discover", s.handleDiscover)
		// Walk 遍历（F-14 迁入发现页）：device_id（已添加设备）或 host+auth（临时设备）二选一
		r.With(authz.RequirePerm("discovery:manage")).Post("/api/discover/walk", s.handleDiscoverWalk)
		r.With(authz.RequirePerm("discovery:manage")).Get("/api/discover/tasks", s.handleListDiscoverTasks)
		r.With(authz.RequirePerm("discovery:manage")).Get("/api/discover/progress/{taskID}", s.handleDiscoverProgress)
		r.With(authz.RequirePerm("discovery:manage")).Post("/api/discover/cancel/{taskID}", s.handleCancelDiscover)
		r.With(authz.RequirePerm("discovery:manage")).Delete("/api/discover/{taskID}", s.handleDeleteDiscover)
		r.With(authz.RequirePerm("discovery:manage")).Delete("/api/discover", s.handleClearDiscover)

		// ---- SSE（登录即可，数据面过滤批次2接入）----
		r.Get("/api/stream", s.handleStream)

		// ---- users（admin 专属）----
		r.With(authz.RequirePerm("users:manage")).Get("/api/users", s.handleListUsers)
		r.With(authz.RequirePerm("users:manage")).Post("/api/users", s.handleCreateUser)
		r.With(authz.RequirePerm("users:manage")).Put("/api/users/{id}", s.handleUpdateUser)
		r.With(authz.RequirePerm("users:manage")).Delete("/api/users/{id}", s.handleDeleteUser)
		r.With(authz.RequirePerm("users:manage")).Get("/api/roles", s.handleListRoles)
		// 用户组与数据面授权（Zabbix：用户组承载数据权限；用户可单独授权）
		r.With(authz.RequirePerm("users:manage")).Get("/api/user-groups", s.handleListUserGroups)
		r.With(authz.RequirePerm("users:manage")).Post("/api/user-groups", s.handleCreateUserGroup)
		r.With(authz.RequirePerm("users:manage")).Put("/api/user-groups/{id}", s.handleUpdateUserGroup)
		r.With(authz.RequirePerm("users:manage")).Delete("/api/user-groups/{id}", s.handleDeleteUserGroup)
		r.With(authz.RequirePerm("users:manage")).Get("/api/user-groups/{id}/members", s.handleGetUserGroupMembers)
		r.With(authz.RequirePerm("users:manage")).Put("/api/user-groups/{id}/members", s.handleSetUserGroupMembers)
		r.With(authz.RequirePerm("users:manage")).Get("/api/data-perms", s.handleListDataPerms)
		r.With(authz.RequirePerm("users:manage")).Put("/api/data-perms", s.handleSetDataPerms)
		r.With(authz.RequirePerm("users:manage")).Post("/api/roles", s.handleCreateRole)
		r.With(authz.RequirePerm("users:manage")).Put("/api/roles/{id}", s.handleUpdateRole)
		r.With(authz.RequirePerm("users:manage")).Delete("/api/roles/{id}", s.handleDeleteRole)
	})

	if s.webFS != nil {
		r.Handle("/*", spaHandler(s.webFS))
	}
	return r
}

// AgentHandler 装配 agent 互联专用路由（独立端口承载，与管理面网络隔离）：
// 自注册与 WebSocket 均以令牌认证，不占用会话体系；/download/agent 提供二进制。
func (s *Server) AgentHandler() http.Handler {
	r := chi.NewRouter()
	r.Use(middleware.RequestID)
	// X-Forwarded-For 仅在配置了可信代理网段时采信（realip.go），默认直连即真实地址。
	if len(s.trustedProxies) > 0 {
		r.Use(trustedRealIP(s.trustedProxies))
	}
	r.Use(recoverLogger(s.logger))

	r.Post("/api/agent/register", s.handleAgentRegister)
	r.Get("/api/agent/ws", func(w http.ResponseWriter, req *http.Request) {
		s.agentHub.HandleWS(w, req)
	})
	r.Get("/download/agent", s.handleDownloadAgent)
	return r
}

// portFromAddr 从监听地址提取端口（":8091" / "127.0.0.1:8091" → "8091"）；无端口返回空。
func portFromAddr(addr string) string {
	_, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return ""
	}
	return port
}

// recoverLogger 将 panic 转为 500 并记录堆栈。
func recoverLogger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			defer func() {
				if rec := recover(); rec != nil {
					logger.Error("http: panic recovered", "panic", rec, "path", req.URL.Path)
					http.Error(w, `{"error":"internal server error"}`, http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, req)
		})
	}
}

// writeJSON 统一 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("http: encode response", "err", err)
	}
}

// writeError 统一错误响应：{"error": "..."}。
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

// withTimeout 为请求派生一个带超时的 context。
func withTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, timeout)
}
