package agent

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
)

// LLDP 邻居轮询器（整改 F-3）：周期遍历计划内全部 SNMP 设备的
// lldpRemTable，把邻居快照整体上报 hub（device_neighbors 表），
// 供拓扑图「从 LLDP 生成连线」使用。内置 agent 与远程 agent 同源生效
// （Uploader 分别为 hub ingest / WebSocket 通道）。

// lldpPollConcurrency 单轮同时探测的设备数上限，避免突发大批建连。
const lldpPollConcurrency = 8

// runLLDPPoller 阻塞轮询直到 ctx 取消。interval 由 RunnerConfig.LLDPInterval
// 控制（0 时 Agent.Start 不会启动本轮询器）。
func runLLDPPoller(ctx context.Context, plans PlansProvider, uploader collector.Uploader, cfg collector.RunnerConfig, logger *slog.Logger) {
	// 错开启动期首轮采集风暴，稍等再跑首轮
	select {
	case <-ctx.Done():
		return
	case <-time.After(3 * time.Second):
	}
	poll := func() {
		// 全局开关门禁（内置 agent：hub 注入的 DB 读取闭包；每次轮询查一次，
		// 5 分钟一次开销可忽略）。关闭时整轮跳过，避免无谓 SNMP walk。
		if cfg.LLDPGate != nil && !cfg.LLDPGate() {
			logger.Debug("agent: lldp polling disabled globally, skipping round")
			return
		}
		planList, err := plans(ctx)
		if err != nil {
			logger.Warn("agent: lldp load plans failed", "err", err)
			return
		}
		sem := make(chan struct{}, lldpPollConcurrency)
		var wg sync.WaitGroup
		for _, p := range planList {
			wg.Add(1)
			go func(p domain.CollectionPlan) {
				defer wg.Done()
				sem <- struct{}{}
				defer func() { <-sem }()
				collectLLDP(ctx, p, cfg, uploader, logger)
			}(p)
		}
		wg.Wait()
	}
	poll()

	ticker := time.NewTicker(cfg.LLDPInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			poll()
		}
	}
}

// collectLLDP 单设备邻居探测。行为约定：
//   - 设备不支持 LLDP / SNMP 不可达 → walk 报错，不上报（hub 保留旧快照）
//   - 支持 LLDP 但无邻居 → 上报空快照（真实清空语义）
func collectLLDP(ctx context.Context, p domain.CollectionPlan, cfg collector.RunnerConfig, uploader collector.Uploader, logger *slog.Logger) {
	// 设备级开关关闭（或 host 设备 Port=0）时跳过；全局开关在 poll 入口与
	// hub ingest 侧两级把门，此处只看计划携带的设备级字段。
	if p.Port == 0 || !p.LLDPEnabled {
		return
	}
	client, err := collector.Dial(collector.ClientConfig{
		Host:           p.Host,
		Port:           p.Port,
		Auth:           p.Auth,
		Timeout:        cfg.Timeout,
		Retries:        cfg.Retries,
		MaxRepetitions: cfg.MaxRepetitions,
	})
	if err != nil {
		logger.Debug("agent: lldp dial failed", "device", p.Name, "err", err)
		return
	}
	defer client.Close()

	neighbors, err := client.WalkLLDPNeighbors()
	if err != nil {
		// 绝大多数设备不支持 LLDP 或子树未启用，Debug 级别避免日志刷屏
		logger.Debug("agent: lldp walk failed", "device", p.Name, "err", err)
		return
	}
	uploader.SubmitNeighbors(ctx, proto.NeighborsReport{
		DeviceID:  p.DeviceID,
		Neighbors: neighbors,
	})
	logger.Debug("agent: lldp neighbors reported", "device", p.Name, "count", len(neighbors))
}
