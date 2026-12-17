// Package agent 管理设备采集 runner 的生命周期。
// M1 中 agent 与 hub 同进程运行（内置模式）：PlansProvider 从数据库
// 编译采集计划，采集结果经 collector.Uploader 直连 hub ingest。
// M2 的远程 agent 进程复用本包，Uploader 换成 WebSocket / SSH 传输。
package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"sync"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/pipeline"
)

// PlansProvider 返回当前应运行的采集计划集合。
type PlansProvider func(ctx context.Context) ([]domain.CollectionPlan, error)

// Agent 调度全部设备 runner，提供整组重建（Reload）能力。
type Agent struct {
	plans    PlansProvider
	uploader collector.Uploader
	cfg      collector.RunnerConfig
	logger   *slog.Logger

	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	wg      sync.WaitGroup
	started bool
	chains  *pipeline.Registry          // 处理链注册表（增量重载时保留）
	runners map[int64]*collector.Runner // 按 deviceID 管理的运行中 runner（增量下发）
}

// New 构造 agent。调用 Start 后开始采集。
func New(plans PlansProvider, uploader collector.Uploader, cfg collector.RunnerConfig, logger *slog.Logger) *Agent {
	if logger == nil {
		logger = slog.Default()
	}
	return &Agent{
		plans:    plans,
		uploader: uploader,
		cfg:      cfg,
		logger:   logger,
	}
}

// Start 启动 agent 并加载首轮采集计划。重复调用是空操作。
func (a *Agent) Start(ctx context.Context) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.started {
		return
	}
	a.ctx, a.cancel = context.WithCancel(ctx)
	a.started = true
	a.chains = pipeline.NewRegistry()
	a.runners = map[int64]*collector.Runner{}
	if err := a.launchLocked(); err != nil {
		a.logger.Error("agent: initial launch failed", "err", err)
	}
	// LLDP 邻居轮询（整改 F-3）：interval=0 禁用
	if a.cfg.LLDPInterval > 0 {
		a.wg.Add(1)
		go func() {
			defer a.wg.Done()
			runLLDPPoller(a.ctx, a.plans, a.uploader, a.cfg, a.logger)
		}()
	}
}

// Stop 停止全部 runner 并等待退出。
func (a *Agent) Stop() {
	a.mu.Lock()
	if !a.started {
		a.mu.Unlock()
		return
	}
	a.cancel()
	a.started = false
	a.mu.Unlock()
	a.wg.Wait()
}

// Reload 增量应用最新计划（设备/模板/宏配置变更后调用）：
//   - 新增设备 → 启动 runner
//   - 移除设备 → 停止 runner
//   - 计划指纹变更（模板/宏/过滤器改动）→ 仅重建该设备的 runner
//
// 未变更设备的 runner 保持运行（counter 基准不重置，图表无空档）。
// planFingerprint 为每个计划计算内容指纹。
func (a *Agent) Reload() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.started {
		return
	}
	plans, err := a.plans(a.ctx)
	if err != nil {
		a.logger.Error("agent: reload load plans failed", "err", err)
		return
	}

	incoming := make(map[int64]domain.CollectionPlan, len(plans))
	fingerprints := make(map[int64]string, len(plans))
	for _, p := range plans {
		incoming[p.DeviceID] = p
		fingerprints[p.DeviceID] = planFingerprint(p)
	}

	// 1. 移除：现有 runner 不在最新计划中，或指纹变更 → 停止并清理其处理链状态
	for devID, r := range a.runners {
		p, exists := incoming[devID]
		if !exists || fingerprints[devID] != r.Fingerprint() {
			r.Stop()
			delete(a.runners, devID)
			a.chains.DropPrefix("d" + strconv.FormatInt(devID, 10) + "/")
			reason := "changed"
			if !exists {
				reason = "removed"
			}
			a.logger.Info("agent: runner stopped", "device", p.Name, "reason", reason)
		}
	}

	// 2. 新增/变更：启动 runner（复用处理链注册表，保留未变更设备的 counter 基准）
	for devID, p := range incoming {
		if _, running := a.runners[devID]; running {
			continue // 指纹未变，保持运行
		}
		runner := collector.NewRunner(p, a.cfg, a.uploader, a.chains, fingerprints[devID])
		a.runners[devID] = runner
		a.wg.Add(1)
		go func(p domain.CollectionPlan) {
			defer a.wg.Done()
			a.logger.Info("agent: runner started", "device", p.Name, "host", p.Host)
			runner.Run(a.ctx)
			a.logger.Info("agent: runner stopped", "device", p.Name)
		}(p)
	}
	a.logger.Info("agent: reload applied", "running", len(a.runners))
}

// planFingerprint 计算计划的稳定内容指纹（版本变更检测）。
func planFingerprint(p domain.CollectionPlan) string {
	data, _ := json.Marshal(p)
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:8])
}

// launchLocked 首次启动：加载计划并按增量路径应用（等价 Reload 的全量新增）。
// 调用方必须持有 a.mu。
func (a *Agent) launchLocked() error {
	plans, err := a.plans(a.ctx)
	if err != nil {
		return fmt.Errorf("agent: load plans: %w", err)
	}
	for _, plan := range plans {
		// 支持 v2c 和 v3（USM），其他版本跳过
		if plan.Auth.Version != domain.SNMPVersion2c && plan.Auth.Version != domain.SNMPVersion3 {
			a.logger.Warn("agent: skip device with unsupported snmp version",
				"device", plan.Name, "version", plan.Auth.Version)
			continue
		}
		fp := planFingerprint(plan)
		runner := collector.NewRunner(plan, a.cfg, a.uploader, a.chains, fp)
		a.runners[plan.DeviceID] = runner
		a.wg.Add(1)
		go func(plan domain.CollectionPlan) {
			defer a.wg.Done()
			a.logger.Info("agent: runner started", "device", plan.Name, "host", plan.Host)
			runner.Run(a.ctx)
			a.logger.Info("agent: runner stopped", "device", plan.Name)
		}(plan)
	}
	a.logger.Info("agent: launched runners", "count", len(plans))
	return nil
}
