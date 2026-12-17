// Command hub 是 go-mon 的中心服务：REST API、Web UI、SSE 实时推送、
// 指标存储与内置采集 agent。单二进制 + PostgreSQL 即可运行。
package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/agent"
	"go-mon/internal/agenthub"
	"go-mon/internal/alerting"
	"go-mon/internal/collector"
	"go-mon/internal/config"
	"go-mon/internal/database"
	"go-mon/internal/domain"
	"go-mon/internal/hostmon"
	"go-mon/internal/secret"
	"go-mon/internal/server"
	"go-mon/internal/setup"
	"go-mon/internal/storage"
	"go-mon/internal/template"
	"go-mon/internal/template/builtin"
	"go-mon/internal/tsdb"
	"go-mon/internal/version"
	"go-mon/web"
)

func main() {
	// -v 与 agent 二进制对齐：输出构建注入的版本号后退出（镜像构建后校验注入用）
	showVer := flag.Bool("v", false, "输出版本号（internal/version 构建注入值）后退出")
	// 忘记密码自救：admin 是唯一账号且密码遗失时，hub 本机执行重置（数据库直连，
	// 不经 API 鉴权——拥有 hub 主机/容器执行权即视为管理员，与 SSH 重置系统密码同语义）。
	resetAdmin := flag.Bool("reset-admin", false, "重置 admin 密码后退出（密码经 -reset-admin-password 指定或随机生成打印）")
	resetAdminPw := flag.String("reset-admin-password", "", "重置后的 admin 密码（至少 8 位；省略则随机生成并打印）")
	flag.Parse()
	if *showVer {
		bt := version.BuildTime
		if bt == "" {
			bt = "未知构建时间"
		}
		fmt.Printf("go-mon-hub %s (built %s)\n", version.Version, bt)
		return
	}
	if *resetAdmin {
		if err := resetAdminPassword(*resetAdminPw); err != nil {
			fmt.Fprintln(os.Stderr, "reset-admin:", err)
			os.Exit(1)
		}
		return
	}

	logger := slog.New(slog.NewTextHandler(os.Stderr, nil))
	slog.SetDefault(logger)

	if err := run(logger); err != nil {
		logger.Error("hub: fatal", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	// 配置加载顺序：进程 env > data/hub.env（安装向导落盘）> 无（进安装向导）。
	if err := config.LoadEnvFile(config.EnvFilePath()); err != nil {
		return err
	}
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 数据库与 schema。DSN 未配置或连接失败 → 安装模式（Zabbix 式向导，
	// 完成 Migrate + 配置落盘后在当前进程热初始化，原位切换到正式服务）。
	// :8090 经 switchHandler 先行承载向导，安装完成后原子替换为正式 handler。
	sw := &switchHandler{}
	httpServer := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           sw,
		ReadHeaderTimeout: 10 * time.Second,
	}
	errCh := make(chan error, 2)
	served := false // :8090 是否已随安装模式先行监听

	connectCtx, connectCancel := context.WithTimeout(ctx, 5*time.Second)
	pool, err := database.Connect(connectCtx, cfg.DatabaseURL)
	connectCancel()
	if err != nil {
		// 安装模式：连接失败（含未配置）一律进入向导。显式 env 配错时表单预填
		// env 值便于修正；安装动作（Migrate）幂等，不会破坏已初始化的库。
		logger.Info("hub: entering setup mode (database unavailable)", "reason", err.Error())
		setupSvc := setup.NewService(cfg.DatabaseURL, config.EnvFilePath(), web.Dist(), logger)
		sw.Store(setupSvc.Handler())
		go func() {
			logger.Info("hub: setup listening", "addr", cfg.HTTPAddr)
			errCh <- httpServer.ListenAndServe()
		}()
		served = true
		var res setup.InstallResult
		select {
		case res = <-setupSvc.Done():
		case <-ctx.Done():
			logger.Info("hub: shutting down (setup mode)")
			_ = httpServer.Shutdown(context.Background())
			return nil
		case err := <-errCh:
			if errors.Is(err, http.ErrServerClosed) {
				return nil
			}
			logger.Error("hub: setup listener failed, shutting down", "err", err)
			return err
		}
		// 向导安装完成：DSN 与 admin 密码仅在内存中过渡给正式启动流程。
		cfg.DatabaseURL = res.DSN
		cfg.AdminPassword = res.AdminPassword
		cfg.DatabaseURLFromEnv = true
		reconnectCtx, reconnectCancel := context.WithTimeout(ctx, 10*time.Second)
		pool, err = database.Connect(reconnectCtx, cfg.DatabaseURL)
		reconnectCancel()
		if err != nil {
			return fmt.Errorf("setup: reconnect after install: %w", err)
		}
		logger.Info("hub: setup complete, continuing startup")
	}
	defer pool.Close()
	if err := database.Migrate(ctx, pool); err != nil {
		return err
	}
	logger.Info("hub: database ready")

	// 主密钥（SNMP 凭据加密）与会话密钥共享 settings 表存储。
	cipher, err := bootstrapMasterKey(ctx, pool, logger)
	if err != nil {
		return err
	}
	store := storage.New(pool, cipher)

	// 内置模板与内置 agent 记录。
	if err := syncBuiltinTemplates(ctx, store, logger); err != nil {
		return err
	}
	// 预置常用全局宏与命名正则（仅写入不存在的，不覆盖用户修改）。
	if err := store.SeedBuiltinGlobalVars(ctx); err != nil {
		logger.Warn("hub: seed builtin global vars failed", "err", err)
	}
	// 清理设备已不存在时的遗留数据（幂等，正常路径已随设备删除联动清理）：
	// current_value 残留会让告警引擎对已删设备反复评估，触发通知轰炸。
	if n, err := store.PurgeOrphanDeviceData(ctx); err != nil {
		logger.Warn("hub: purge orphan device data failed", "err", err)
	} else if n > 0 {
		logger.Info("hub: purged orphan device data", "deleted", n)
	}
	// 清理模板已不存在的悬空告警规则（template_id 为空，模板删除外键 SET NULL
	// 残留）：悬空规则会对所有设备持续告警且永不恢复。
	if n, err := store.DeleteDanglingAlertRules(ctx); err != nil {
		logger.Warn("hub: delete dangling alert rules failed", "err", err)
	} else if n > 0 {
		logger.Info("hub: deleted dangling alert rules", "deleted", n)
	}
	var builtinAgentID int64
	builtinAgentID, err = store.EnsureBuiltinAgent(ctx, cfg.BuiltinAgentName)
	if err != nil {
		return err
	}

	// 首启引导管理员账号。
	if err := bootstrapAdmin(ctx, store, cfg.AdminPassword, logger); err != nil {
		return err
	}
	// 无角色用户补绑内置角色（旧版本首启账号 role_id NULL → 登录 403 的自愈）。
	repairUserRoles(ctx, store, logger)

	// 指标存储（后台定时 flush）。
	tsdbStore := tsdb.New(pool, time.Minute)
	go tsdbStore.Run(ctx)

	// 内置 agent：进程内直连 ingest，只采集未分配设备。
	sseHub := server.NewSSEHub()
	ingest := server.NewIngest(store, tsdbStore, sseHub)
	ag := agent.New(loadPlans(store), ingest, runnerConfig(cfg, store), logger)
	ag.Start(ctx)

	// 主机自监控（Beszel 式）：内置 agent 采集 hub 所在机器的系统指标。
	// 配置三层：环境总开关 GOMON_HOST_MONITOR（=0 整体关闭内置机器监控）；
	// 页面开关 agents.host_monitor（内置 agent 行，agent 页“编辑”表单可改）；
	// 每-agent 间隔 agents.host_interval_sec（0 = 全局 GOMON_HOST_MONITOR_INTERVAL）。
	// watcher 循环每 10s 对齐配置（启停/重建采集器），页面改动热生效无需重启。
	hostname, _ := os.Hostname()
	if cfg.HostMonitor && builtinAgentID > 0 {
		hm := &builtinHostMonitor{
			store:           store,
			ingest:          ingest,
			logger:          logger,
			builtinAgentID:  builtinAgentID,
			hostname:        hostname,
			defaultInterval: time.Duration(cfg.HostMonitorIntervalSec) * time.Second,
			netAllow:        cfg.HostMonitorNetAllow,
			dockerEndpoint:  cfg.HostMonitorDocker,
			hostFS:          os.Getenv("GOMON_HOSTMON_HOSTFS"),
		}
		go hm.Run(ctx)
		logger.Info("hub: builtin host monitor watcher started", "host", hostname)
	}

	// 内置 agent 统计：每 30 秒从 plans + runtime 更新内置 agent 的统计字段。
	// 远程 agent 的统计经 WebSocket MsgStats 上报，内置 agent 无 WS 路径，直接写库。
	go builtinAgentStatsLoop(ctx, store, ag, ingest, loadPlans(store), time.Now(), cfg.BuiltinAgentName)

	// 数据生命周期（TimescaleDB 策略自治）：启动时把 retention/compression 后台 job
	// 参数对齐到配置（settings 持久化值优先于环境变量默认），在线生效无需重启；
	// 聚合刷新、分区创建/DROP 全部由 TimescaleDB 后台 job 自治。
	baseRetention := tsdb.RetentionConfig{
		RawDays:         cfg.RetentionRawDays,
		FiveMinDays:     cfg.RetentionFiveMinDays,
		OneHourDays:     cfg.RetentionOneHourDays,
		CompressionDays: cfg.RetentionCompressionDays,
	}
	retentionCfg, err := tsdb.LoadRetention(ctx, pool, baseRetention)
	if err != nil {
		return err
	}
	if err := tsdb.ApplyRetentionPolicies(ctx, pool, retentionCfg); err != nil {
		logger.Error("hub: apply retention policies failed", "err", err)
	}
	go tsdb.RunHousekeeperLoop(ctx, pool, retentionCfg, allPlansProvider(store), time.Hour)
	// 设备在线心跳：每分钟写内置指标，复用采集存储管线供在线热图查询。
	go tsdb.RunHeartbeatLoop(ctx, tsdbStore, time.Minute, store.ListDevices)
	logger.Info("hub: retention policy active",
		"raw_days", retentionCfg.RawDays,
		"five_min_days", retentionCfg.FiveMinDays,
		"one_hour_days", retentionCfg.OneHourDays,
		"compression_days", retentionCfg.CompressionDays,
		"log_days", cfg.LogRetentionDays)

	// 日志清理：与保留策略同周期（每小时检查一次）
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if err := store.PurgeOldLogs(ctx, cfg.LogRetentionDays); err != nil {
					logger.Warn("hub: purge old logs failed", "err", err)
				}
			}
		}
	}()

	// 告警引擎：周期评估告警规则对实时值的阈值条件。
	// GOMON_EXTERNAL_URL 为对外访问地址（如 https://mon.example.com），
	// 用于告警消息中的 {{EVENT.GRAPHURL}} 图表链接；未设置时不带链接。
	alertEngine := alerting.NewEngine(store, 30*time.Second, os.Getenv("GOMON_EXTERNAL_URL"), tsdbStore, logger)
	// 通知抗风暴参数（G-4 worker 池 / F-4 风暴聚合与抖动抑制），见 config 注释。
	alertEngine.SetNotifyOptions(cfg.AlertNotifyWorkers, cfg.AlertGroupThreshold, cfg.AlertFlapWindowSec)
	go alertEngine.Run(ctx)
	logger.Info("hub: alerting engine started", "interval", "30s",
		"notify_workers", cfg.AlertNotifyWorkers, "group_threshold", cfg.AlertGroupThreshold,
		"flap_window_sec", cfg.AlertFlapWindowSec)

	// 远程 agent 接入：WebSocket 认证/心跳/计划下发，数据同样汇入 ingest。
	agentHub := agenthub.New(store, ingest, remotePlansProvider(store), logger)
	go func() {
		ticker := time.NewTicker(time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				agentHub.ReapTimeouts(ctx)
			}
		}
	}()

	// HTTP 服务。
	srv, err := server.New(store, tsdbStore, ingest, ag, agentHub, server.AgentHubConfig{
		RegistrationToken:       cfg.AgentRegistrationToken,
		DiscoveryProbeTimeoutMS: cfg.DiscoveryProbeTimeoutMS,
	}, web.Dist(), logger)
	if err != nil {
		return err
	}
	srv.Retention = retentionCfg
	srv.ExternalURL = os.Getenv("GOMON_EXTERNAL_URL")
	alertEngine.SetBaseURL(srv.ExternalURL)
	srv.Discovery = alertEngine // 自动发现/自注册事件 → 发现类告警动作
	srv.TriggerValidate = alertEngine
	srv.ProblemClose = alertEngine // 手动关闭问题（告警引擎实现，记账防关闭后复活）
	srv.PlansFn = allPlansProvider(store)
	// 报表定时发送（F-6）：每分钟检查 report_schedules，到点经手动发送同链路推送。
	go srv.RunReportScheduler(ctx)
	logger.Info("hub: report scheduler started", "tick", "1m")
	// agent 互联专用端口：自注册 / WebSocket / 二进制下载，与管理面网络隔离
	// （Zabbix trapper 语义）；AgentAddr 同时经 /api/health 下发给前端拼命令。
	srv.AgentAddr = cfg.AgentHTTPAddr
	agentServer := &http.Server{
		Addr:              cfg.AgentHTTPAddr,
		Handler:           srv.AgentHandler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	// 管理面 handler：正常模式首次绑定；安装模式此处原子替换掉向导 handler
	// （热初始化，同一监听器无中断），setup API 物理下线。
	sw.Store(srv.Handler())
	go func() {
		if served {
			logger.Info("hub: listening (setup handler swapped)", "addr", cfg.HTTPAddr)
			return
		}
		logger.Info("hub: listening", "addr", cfg.HTTPAddr)
		errCh <- httpServer.ListenAndServe()
	}()
	go func() {
		logger.Info("hub: agent listening", "addr", cfg.AgentHTTPAddr)
		errCh <- agentServer.ListenAndServe()
	}()

	// 优雅退出（信号与监听失败共用）：停 HTTP/agent 服务 + 停采集器 + 刷时序缓冲。
	cleanup := func() {
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = httpServer.Shutdown(shutdownCtx)
		_ = agentServer.Shutdown(shutdownCtx)
		ag.Stop()
		// 进程退出前把时序缓冲刷入数据库。
		flushCtx, cancelFlush := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelFlush()
		if err := tsdbStore.Flush(flushCtx); err != nil {
			logger.Warn("hub: final flush failed", "err", err)
		}
	}
	select {
	case <-ctx.Done():
		logger.Info("hub: shutting down")
		cleanup()
		return nil
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		// 监听失败（如端口被占）：同样走优雅退出，不能跳过 agent 停止与
		// 时序缓冲 flush——否则内存缓冲样本全部丢失（2026-11 复查 G-3）。
		logger.Error("hub: listener failed, shutting down", "err", err)
		cleanup()
		return err
	}
}

// switchHandler 支持 handler 原位切换：安装模式先承载 setup router，向导完成
// 热初始化后原子替换为正式 Server.Handler——同一监听器，在途请求平滑过渡。
type switchHandler struct {
	cur atomic.Pointer[http.Handler]
}

// Store 原子替换当前 handler。
func (h *switchHandler) Store(hd http.Handler) { h.cur.Store(&hd) }

func (h *switchHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if p := h.cur.Load(); p != nil {
		(*p).ServeHTTP(w, r)
		return
	}
	http.Error(w, "hub: handler not ready", http.StatusServiceUnavailable)
}

// bootstrapMasterKey 装载 SNMP 凭据加密主密钥：
// 环境变量 GOMON_MASTER_KEY（64 位 hex）优先，否则生成并持久化到 settings。
func bootstrapMasterKey(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) (*secret.Cipher, error) {
	if encoded := os.Getenv("GOMON_MASTER_KEY"); encoded != "" {
		key, err := secret.ParseKey(encoded)
		if err != nil {
			return nil, err
		}
		return secret.NewCipher(key)
	}
	// settings 表访问在 storage.Store 之前，直接查库。
	var value string
	err := pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = 'master_key'`).Scan(&value)
	if errors.Is(err, pgx.ErrNoRows) {
		encoded, err := secret.GenerateKey()
		if err != nil {
			return nil, err
		}
		_, err = pool.Exec(ctx, `INSERT INTO settings (key, value) VALUES ('master_key', $1)`, encoded)
		if err != nil {
			return nil, err
		}
		key, err := secret.ParseKey(encoded)
		if err != nil {
			return nil, err
		}
		logger.Info("hub: generated new master key (set GOMON_MASTER_KEY to pin it)")
		return secret.NewCipher(key)
	}
	if err != nil {
		return nil, err
	}
	key, err := secret.ParseKey(value)
	if err != nil {
		return nil, err
	}
	return secret.NewCipher(key)
}

// resetAdminPassword 忘记密码自救：直连数据库更新 admin 密码后退出。
// 密码变更会自增 session_epoch（UpdateUserAdmin），admin 的存量会话全部失效。
// 同时把 admin 恢复为启用态：唯一 admin 被禁用且密码遗失时本命令是唯一恢复途径。
func resetAdminPassword(newPassword string) error {
	if err := config.LoadEnvFile(config.EnvFilePath()); err != nil {
		return err
	}
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return err
	}
	if cfg.DatabaseURL == "" {
		return fmt.Errorf("数据库未配置（data/hub.env 缺失且未设置 GOMON_DATABASE_URL），请先完成安装")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := database.Connect(ctx, cfg.DatabaseURL)
	if err != nil {
		return fmt.Errorf("连接数据库失败: %w", err)
	}
	defer pool.Close()
	store := storage.New(pool, nil)
	u, err := store.GetUserByUsername(ctx, "admin")
	if errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("admin 账号不存在，请用其他管理员账号在「用户管理」中重置")
	}
	if err != nil {
		return err
	}
	if newPassword == "" {
		raw := make([]byte, 8)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		newPassword = hex.EncodeToString(raw)
	}
	if len(newPassword) < 8 {
		return fmt.Errorf("密码至少 8 位")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	hashStr := string(hash)
	disabled := false
	if err := store.UpdateUserAdmin(ctx, u.ID, nil, &disabled, nil, &hashStr, nil); err != nil {
		return fmt.Errorf("更新密码失败: %w", err)
	}
	fmt.Println("admin 密码已重置（原会话已全部失效），新密码：")
	fmt.Println(newPassword)
	if u.Disabled {
		fmt.Println("注：该账号原为禁用状态，已随重置恢复启用。")
	}
	return nil
}

// bootstrapAdmin 首次启动时创建 admin 账号。
func bootstrapAdmin(ctx context.Context, store *storage.Store, password string, logger *slog.Logger) error {
	n, err := store.CountUsers(ctx)
	if err != nil {
		return err
	}
	if n > 0 {
		return nil
	}
	if password == "" {
		raw := make([]byte, 9)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		password = hex.EncodeToString(raw)
		logger.Info("hub: generated admin password", "username", "admin", "password", password)
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return err
	}
	_, err = store.CreateUser(ctx, "admin", string(hash))
	if err != nil {
		return err
	}
	logger.Info("hub: admin user created", "username", "admin")
	return nil
}

// repairUserRoles 启动自愈：旧版本创建的无角色用户补绑内置角色（幂等）。
// 典型场景：容器全新部署后 admin 的 role_id 为 NULL，登录即 403。
func repairUserRoles(ctx context.Context, store *storage.Store, logger *slog.Logger) {
	if err := store.RepairUserRoles(ctx); err != nil {
		logger.Warn("hub: repair user roles failed", "err", err)
	}
}

// syncBuiltinTemplates 读取 embed 的内置模板并写入数据库，
// 模板名取 YAML 的 template 字段（而非文件名），与自定义模板命名一致。
func syncBuiltinTemplates(ctx context.Context, store *storage.Store, logger *slog.Logger) error {
	entries, err := fs.Glob(builtin.FS, "*.yaml")
	if err != nil {
		return err
	}
	files := map[string]string{}
	// 用户已删除的内置模板不再 seed（墓碑登记，对齐 Zabbix：内置模板可删除；
	// 想恢复官方版本从 settings 去掉墓碑名单后重启即可）。
	deleted, err := store.DeletedBuiltinTemplateNames(ctx)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		content, err := builtin.FS.ReadFile(entry)
		if err != nil {
			return err
		}
		f, err := template.Parse(string(content))
		if err != nil {
			return fmt.Errorf("builtin template %s: %w", entry, err)
		}
		if deleted[f.Template] {
			continue
		}
		files[f.Template] = string(content)
	}
	if err := store.SyncBuiltinTemplates(ctx, files); err != nil {
		return err
	}
	// 内置模板触发器同步：triggers 段 → alert_rules（对齐 Zabbix：触发器定义在模板上）。
	tpls, err := store.ListTemplates(ctx)
	if err != nil {
		return err
	}
	idByName := map[string]int64{}
	userModified := map[string]bool{}
	for _, t := range tpls {
		if t.Builtin {
			idByName[t.Name] = t.ID
			userModified[t.Name] = t.UserModified
		}
	}
	// 发布物退役的内置模板清退（如版本移除官方模板）：DB 中 builtin 且不在当前
	// embed 集合、未被用户定制 → 联动删除模板触发器并删除模板（DeleteTemplate
	// 自动登记墓碑，重启/回滚不复活）；被设备挂载（TemplateInUseError）或已定制
	// 则保留，记日志提示用户手动处理。
	for _, t := range tpls {
		if !t.Builtin || files[t.Name] != "" || t.UserModified || deleted[t.Name] {
			continue
		}
		if err := store.DeleteTemplateTriggerRules(ctx, t.ID); err != nil {
			logger.Warn("hub: retire builtin template trigger rules failed", "template", t.Name, "err", err)
			continue
		}
		if err := store.DeleteTemplate(ctx, t.ID); err != nil {
			logger.Warn("hub: retire builtin template failed（设备挂载中请手动调整后删除）", "template", t.Name, "err", err)
			continue
		}
		logger.Info("hub: retired builtin template removed", "template", t.Name)
		delete(idByName, t.Name)
		delete(userModified, t.Name)
	}
	for name, yamlText := range files {
		id, ok := idByName[name]
		if !ok {
			continue
		}
		// 用户定制过的内置模板跳过触发器同步与孤儿清理：其触发器以用户保存
		// 的版本为准（保存模板时已按 YAML 同步），不能被发布物启动覆盖。
		if userModified[name] {
			continue
		}
		rules, err := template.TriggerRules(yamlText)
		if err != nil {
			return fmt.Errorf("builtin trigger sync %s: %w", name, err)
		}
		if err := store.SyncTemplateTriggers(ctx, id, name, rules); err != nil {
			return err
		}
		// 孤儿手工规则清理：旧版本允许在内置模板上添加触发器（无 trigger_key），
		// 升级后 YAML 被发布物对齐——这些规则页面不可见却仍会触发告警。这里按
		// 名称白名单清理（自定义模板不经此路径，手工规则不受影响）。
		keep := make([]string, len(rules))
		for i, rr := range rules {
			keep[i] = rr.Name
		}
		if n, err := store.DeleteOrphanManualRules(ctx, id, keep); err != nil {
			logger.Warn("hub: cleanup orphan manual rules failed", "template", name, "err", err)
		} else if n > 0 {
			logger.Info("hub: cleaned orphan manual rules", "template", name, "removed", n)
		}
	}
	return nil
}

// loadPlans 返回内置 agent 的采集计划装配函数（仅未分配设备）。
func loadPlans(store *storage.Store) agent.PlansProvider {
	return func(ctx context.Context) ([]domain.CollectionPlan, error) {
		return compileDevicePlans(ctx, store, nil)
	}
}

// allPlansProvider 返回 housekeeper 用的全量计划装配函数（含远程 agent 设备）。
func allPlansProvider(store *storage.Store) tsdb.PlansProvider {
	return func(ctx context.Context) ([]domain.CollectionPlan, error) {
		return compileAllDevicePlans(ctx, store)
	}
}

// compileDevicePlans 编译指定采集方的设备计划：
// agentID 为 nil 表示内置 agent（只采集未分配设备），否则采集分配给该远程 agent 的设备。
func compileDevicePlans(ctx context.Context, store *storage.Store, agentID *int64) ([]domain.CollectionPlan, error) {
	return compilePlansFiltered(ctx, store, func(d domain.Device) bool {
		if agentID == nil {
			return d.AgentID == nil
		}
		return d.AgentID != nil && *d.AgentID == *agentID
	})
}

// compileAllDevicePlans 编译全部设备的采集计划（housekeeper per-metric 保留期推导用）。
func compileAllDevicePlans(ctx context.Context, store *storage.Store) ([]domain.CollectionPlan, error) {
	return compilePlansFiltered(ctx, store, nil)
}

// compilePlansFiltered 按设备过滤条件编译采集计划（filter 为 nil 表示全部设备）。
// 生效模板 = 设备显式挂载 ∪ 卡片模板关联的监控模板。
func compilePlansFiltered(ctx context.Context, store *storage.Store, filter func(domain.Device) bool) ([]domain.CollectionPlan, error) {
	devices, err := store.ListDevices(ctx)
	if err != nil {
		return nil, err
	}
	templates, err := store.ListTemplates(ctx)
	if err != nil {
		return nil, err
	}
	// 全局宏与命名正则（变更后经 Reload 重编译生效）
	globals, err := store.GlobalMacrosMap(ctx)
	if err != nil {
		return nil, err
	}
	regexes, err := store.GlobalRegexesMap(ctx)
	if err != nil {
		return nil, err
	}
	transforms, err := store.GlobalTransformsList(ctx)
	if err != nil {
		return nil, err
	}
	vars := domain.GlobalVars{Macros: globals, Regexes: regexes, Transforms: transforms}
	byID := make(map[int64]domain.Template, len(templates))
	for _, t := range templates {
		byID[t.ID] = t
	}
	plans := make([]domain.CollectionPlan, 0, len(devices))
	for _, d := range devices {
		if filter != nil && !filter(d) {
			continue
		}
		// 主机自监控设备（kind=host）无 SNMP 采集：指标由 agent 内部 hostmon
		// 上报，即使误挂了 SNMP 模板也不编译计划（防误操作打爆不存在的探针）。
		if d.Kind == domain.DeviceKindHost {
			continue
		}
		templateIDs := d.TemplateIDs
		if d.CardTemplateID != nil {
			if ct, err := store.GetCardTemplate(ctx, *d.CardTemplateID); err == nil {
				templateIDs = unionIDs(templateIDs, ct.TemplateIDs)
			}
		}
		attached := make([]domain.Template, 0, len(templateIDs))
		for _, id := range templateIDs {
			t, ok := byID[id]
			if !ok {
				continue
			}
			// 模板 kind 与设备 kind 隔离（对齐 Zabbix 主机组/模板分组）：
			// 主机模板只服务主机设备（主机设备本身不编译 SNMP 计划，已上方跳过），
			// SNMP 误挂主机模板时静默剔除告警绑定，防伪 OID 计划生成采集噪音。
			if t.Kind == template.KindHost {
				continue
			}
			attached = append(attached, t)
		}
		if len(attached) == 0 {
			continue
		}
		plan, err := template.Compile(d, attached, templates, d.Auth.Community, vars)
		if err != nil {
			continue // 单设备配置问题不阻断其余设备
		}
		plans = append(plans, *plan)
	}
	return plans, nil
}

// remotePlansProvider 返回远程 agent 的计划装配函数（含版本指纹）。
func remotePlansProvider(store *storage.Store) agenthub.PlansProvider {
	return func(ctx context.Context, agentID int64) ([]domain.CollectionPlan, string, error) {
		plans, err := compileDevicePlans(ctx, store, &agentID)
		if err != nil {
			return nil, "", err
		}
		return plans, planVersion(plans), nil
	}
}

// planVersion 以计划 JSON 的 SHA-256 前 16 位作为配置指纹。
func planVersion(plans []domain.CollectionPlan) string {
	data, err := json.Marshal(plans)
	if err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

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

// runnerConfig 将进程配置映射为采集 runner 参数。
// LLDPGate 注入全局 LLDP 采集开关闭包（内置 agent 每轮轮询前查 settings）。
func runnerConfig(cfg config.HubConfig, store *storage.Store) collector.RunnerConfig {
	rc := collector.DefaultRunnerConfig()
	rc.Timeout = time.Duration(cfg.SNMPTimeoutSeconds) * time.Second
	rc.Retries = cfg.SNMPRetries
	rc.MaxRepetitions = cfg.MaxRepetitions
	rc.LLDPInterval = time.Duration(cfg.LLDPIntervalSec) * time.Second
	rc.LLDPGate = func() bool { return store.LLDPPollingEnabled(context.Background()) }
	return rc
}

// builtinHostMonitor 是内置 agent 的主机自监控启停控制器：
// 监视 agents.host_monitor / host_interval_sec（agent 页“编辑”表单的配置）
// 与环境总开关组合出的目标状态，必要时 stop/重建 hostmon 采集器。
// 设备记录与内置模板绑定每轮幂等重申（用户误删设备后自动恢复）。
type builtinHostMonitor struct {
	store          *storage.Store
	ingest         collector.Uploader
	logger         *slog.Logger
	builtinAgentID int64
	hostname       string
	// defaultInterval 是全局默认间隔（GOMON_HOST_MONITOR_INTERVAL），
	// agent 行 host_interval_sec>0 时覆盖该值。
	defaultInterval time.Duration
	// netAllow 网卡白名单正则（空 = 默认黑名单）。
	netAllow string
	// dockerEndpoint 是 Docker Engine API 入口（容器监控；空 = 默认套接字，"-" 关闭）。
	dockerEndpoint string
	// hostFS 是宿主根只读挂载路径（hub 为容器部署时新宿主视角文件系统用量；空关）。
	hostFS string

	mu       sync.Mutex
	cancel   context.CancelFunc // 当前采集器停止句柄
	deviceID int64
	interval time.Duration
}

// Run 循环每 10s 对齐一次配置；每次变更（开关/间隔/设备重建）都会
// 停旧起新，无变化时保持不动（对采集零扰动）。
func (b *builtinHostMonitor) Run(ctx context.Context) {
	tick := time.NewTicker(10 * time.Second)
	defer tick.Stop()
	b.reconcile(ctx)
	for {
		select {
		case <-ctx.Done():
			b.Stop()
			return
		case <-tick.C:
			b.reconcile(ctx)
		}
	}
}

// reconcile 读取 agent 行配置并按需启停。
func (b *builtinHostMonitor) reconcile(ctx context.Context) {
	a, err := b.store.GetAgentByID(ctx, b.builtinAgentID)
	if err != nil {
		b.logger.Warn("hub: host monitor reconcile failed", "err", err)
		b.Stop()
		return
	}
	target := a.HostMonitor
	interval := b.defaultInterval
	if interval <= 0 {
		interval = hostmon.DefaultInterval
	}
	if a.HostIntervalSec > 0 {
		interval = time.Duration(a.HostIntervalSec) * time.Second
	}

	if !target {
		b.mu.Lock()
		running := b.cancel != nil
		b.mu.Unlock()
		if running {
			b.Stop()
			b.logger.Info("hub: host monitor stopped (agent panel switch off)")
			// 设备静止态：unknown（采集停止）。
			_ = b.store.SetHostDeviceStatus(ctx, b.builtinAgentID, domain.DeviceUnknown)
		}
		return
	}

	// 幂等重申设备记录（含默认布局/模板绑定补齐）。
	devID, err := b.store.EnsureHostDevice(ctx, b.builtinAgentID, b.hostname+" (hub)", b.hostname, hostmon.HostTemplateKey)
	if err != nil {
		b.logger.Warn("hub: ensure host device failed", "err", err)
		return
	}

	// 静态系统信息对齐（发行版/内核/架构；内核升级后经此处更新设备 sys_info）。
	si := hostmon.SysInfo("")
	if err := b.store.UpdateDeviceSysInfo(ctx, devID, si); err != nil {
		b.logger.Warn("hub: update device sys_info failed", "device", devID, "err", err)
	}

	b.mu.Lock()
	curDev, curInt, running := b.deviceID, b.interval, b.cancel != nil
	b.mu.Unlock()
	if running && curDev == devID && curInt == interval {
		return // 无变化
	}
	b.Stop()
	cfg := hostmon.Config{
		DeviceID:       devID,
		AgentID:        0, // 内置路径统计计入内置 agent
		Interval:       interval,
		NetAllow:       b.netAllow,
		DockerEndpoint: b.dockerEndpoint,
		HostFS:         b.hostFS,
		Logger:         b.logger,
	}
	runCtx, cancel := context.WithCancel(ctx)
	b.mu.Lock()
	b.cancel, b.deviceID, b.interval = cancel, devID, interval
	b.mu.Unlock()
	go func() {
		hostmon.New(cfg, b.ingest, b.logger).Run(runCtx)
	}()
	b.logger.Info("hub: host monitor running", "device", devID, "interval", interval.String(), "host", b.hostname)
}

// Stop 停止当前采集器（若有）。
func (b *builtinHostMonitor) Stop() {
	b.mu.Lock()
	cancel := b.cancel
	b.cancel, b.deviceID, b.interval = nil, 0, 0
	b.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// builtinAgentStatsLoop 每 30 秒更新内置 agent 的运行统计（设备数/指标数/采集速率/内存/运行时长等）。
// 内置 agent 无 WebSocket 连接，直接写库；采集量计数来自 Ingest 的内置路径计数器。
func builtinAgentStatsLoop(ctx context.Context, store *storage.Store, ag *agent.Agent, ingest *server.Ingest, plansFn agent.PlansProvider, startedAt time.Time, name string) {
	builtinID, err := store.EnsureBuiltinAgent(ctx, name)
	if err != nil {
		slog.Warn("hub: ensure builtin agent for stats", "err", err)
		return
	}
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			planCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			plans, err := plansFn(planCtx)
			cancel()
			if err != nil {
				continue
			}
			seriesCount := 0
			for _, p := range plans {
				for _, g := range p.Groups {
					seriesCount += len(g.Metrics)
				}
			}
			st := ingest.BuiltinStats()
			var mem runtime.MemStats
			runtime.ReadMemStats(&mem)
			uptime := int64(time.Since(startedAt).Seconds())
			if err := store.UpdateAgentStats(ctx, builtinID,
				seriesCount, st.ItemsCollected, float64(st.CycleValues)/30.0,
				0, float64(mem.Alloc)/1048576, runtime.NumGoroutine(),
				st.CollectErrors, st.LastCollectAt, uptime, 0, 0); err != nil {
				slog.Warn("hub: update builtin agent stats failed", "err", err)
			}
		}
	}
}
