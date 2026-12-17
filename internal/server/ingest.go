package server

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"time"

	"go-mon/internal/collector"
	"go-mon/internal/domain"
	"go-mon/internal/proto"
	"go-mon/internal/storage"
	"go-mon/internal/tsdb"
)

// Ingest 是采集数据入库中枢，实现 collector.Uploader：
// 内置 agent 经进程内直调写入；M2 远程 agent 的传输层最终也汇入此处。
type Ingest struct {
	store *storage.Store
	tsdb  *tsdb.Store
	sse   *SSEHub

	// 采集量统计（内置 agent 统计用；远程 agent 在自己的 HubLink 里独立计数）。
	// 只统计经内置 agent 路径（AgentID==0）提交的数据。
	itemsCollected  atomic.Int64 // 累计采集值数
	collectErrors   atomic.Int64 // 累计采集错误（realtime 上报的失败）
	valuesThisCycle atomic.Int64 // 本统计周期的值数（builtinAgentStatsLoop 周期性取走并清零）
	lastCollectAt   atomic.Int64 // 最近一次采集的 Unix 时间戳
}

// NewIngest 构造 Ingest。
func NewIngest(store *storage.Store, tsdbStore *tsdb.Store, hub *SSEHub) *Ingest {
	return &Ingest{store: store, tsdb: tsdbStore, sse: hub}
}

// samplesEvent 是 SSE samples 事件的载荷。
type samplesEvent struct {
	DeviceID int64           `json:"device_id"`
	Samples  []domain.Sample `json:"samples"`
}

// statusEvent 是 SSE status 事件的载荷。
type statusEvent struct {
	DeviceID  int64               `json:"device_id"`
	Status    domain.DeviceStatus `json:"status"`
	LastError string              `json:"last_error,omitempty"`
	At        time.Time           `json:"at"`
}

// SubmitSamples 将批量样本写入时序存储与实时表，并推送 SSE。
func (g *Ingest) SubmitSamples(ctx context.Context, batch proto.SampleBatch) {
	if len(batch.Samples) == 0 {
		return // 空 batch 不写库不推送（避免前端收到 samples: null）
	}
	// 内置 agent 路径计数（远程 agent 的 AgentID>0，在自身 HubLink 计数）
	if batch.AgentID == 0 {
		n := int64(len(batch.Samples))
		g.itemsCollected.Add(n)
		g.valuesThisCycle.Add(n)
		g.lastCollectAt.Store(time.Now().Unix())
	}
	slog.Debug("ingest: samples received", "device", batch.DeviceID, "count", len(batch.Samples))
	// 设备已删除时丢弃整批：远程 agent 的采集计划未同步期间仍可能推送旧设备
	// 数据，若照写 current_value 会重建幽灵 series，告警引擎对已删设备反复评估
	// 触发通知轰炸。查询出错时放行（瞬时故障不应丢采集数据）。
	var exists bool
	if err := g.store.Pool().QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM devices WHERE id = $1)`, batch.DeviceID).Scan(&exists); err != nil {
		slog.Warn("ingest: device existence check failed, keep batch", "device", batch.DeviceID, "err", err)
	} else if !exists {
		slog.Warn("ingest: drop samples for deleted device", "device", batch.DeviceID, "count", len(batch.Samples))
		return
	}
	for _, sm := range batch.Samples {
		if err := g.tsdb.Add(sm); err != nil {
			slog.Warn("ingest: buffer sample failed", "series", sm.SeriesKey, "err", err)
		}
	}
	if err := g.store.UpsertCurrentValues(ctx, batch.DeviceID, batch.Samples); err != nil {
		slog.Warn("ingest: upsert current values failed", "device", batch.DeviceID, "err", err)
	}
	// 名称模板自动展开：批内携带 sysName 文本（60s 周期）时触发，
	// AutoRenameDevice 内部幂等（仅模板名生效），撞名自动加后缀避让。
	// 注意标量组 series_key 无实例尾段（形如 d7/system/sysName）。
	for _, sm := range batch.Samples {
		if sm.TextValue != "" && strings.HasSuffix(sm.SeriesKey, "/system/sysName") {
			if err := g.store.AutoRenameDevice(ctx, batch.DeviceID, sm.TextValue); err != nil {
				slog.Warn("ingest: auto rename failed", "device", batch.DeviceID, "err", err)
			}
			break
		}
	}
	g.sse.Publish("samples", samplesEvent{DeviceID: batch.DeviceID, Samples: batch.Samples})
}

// SubmitRealtime 更新设备运行状态并推送 SSE。
// 状态变化时写 agent 日志（available↔unreachable 转换），便于排查设备可用性问题。
func (g *Ingest) SubmitRealtime(ctx context.Context, update proto.RealtimeUpdate) {
	// 内置 agent 路径：失败上报计入采集错误计数
	if update.AgentID == 0 && update.LastError != "" {
		g.collectErrors.Add(1)
	}
	// 状态转换检测：读旧状态，不同则记日志
	var oldStatus string
	err := g.store.Pool().QueryRow(ctx,
		`SELECT status FROM devices WHERE id = $1`, update.DeviceID).Scan(&oldStatus)
	stateChanged := err == nil && oldStatus != string(update.Status)

	lastSeen := update.At
	if err := g.store.SetDeviceRuntime(ctx, update.DeviceID, update.Status, &lastSeen, update.LastError); err != nil {
		slog.Warn("ingest: set device runtime failed", "device", update.DeviceID, "err", err)
	}

	// 采集异常同步：runner 按组上报持续静默指标（空清单 = 清除该组登记）。
	// 仅分组上报路径携带 Group；hostmon / 失败上报等无分组语义时跳过。
	if update.Group != "" {
		inputs := make([]storage.CollectionIssueInput, 0, len(update.MetricIssues))
		for _, iss := range update.MetricIssues {
			inputs = append(inputs, storage.CollectionIssueInput{Symbol: iss.Symbol, Reason: iss.Reason, Since: iss.Since})
		}
		if err := g.store.SyncCollectionIssues(ctx, update.DeviceID, update.Group, inputs); err != nil {
			slog.Warn("ingest: sync collection issues failed", "device", update.DeviceID, "group", update.Group, "err", err)
		}
	}

	if stateChanged {
		detail := fmt.Sprintf("status %s -> %s", oldStatus, update.Status)
		if update.LastError != "" {
			detail += " (" + update.LastError + ")"
		}
		g.store.LogAgentEvent(ctx, update.AgentID, "", "collect_status", detail)
		slog.Info("ingest: device status changed", "device", update.DeviceID, "from", oldStatus, "to", update.Status)
	}

	g.sse.Publish("status", statusEvent{
		DeviceID:  update.DeviceID,
		Status:    update.Status,
		LastError: update.LastError,
		At:        update.At,
	})
}

// SubmitInstances 物化实例集合。
func (g *Ingest) SubmitInstances(ctx context.Context, set proto.InstanceSet) {
	if err := g.store.UpsertInstances(ctx, set); err != nil {
		slog.Warn("ingest: upsert instances failed", "device", set.DeviceID, "group", set.Group, "err", err)
		return
	}
	if len(set.Instances) > 0 {
		slog.Debug("ingest: instances upserted", "device", set.DeviceID, "group", set.Group, "count", len(set.Instances))
	}
}

// SubmitNeighbors 落库 LLDP 邻居快照（整体替换语义，整改 F-3）。
// 全局 LLDP 采集开关关闭时丢弃上报（兜底远程 agent 路径——远程计划
// 无法即时感知 hub 全局开关，设备级开关随计划生效，此处只查全局）。
func (g *Ingest) SubmitNeighbors(ctx context.Context, report proto.NeighborsReport) {
	if report.DeviceID <= 0 {
		return
	}
	if !g.store.LLDPPollingEnabled(ctx) {
		slog.Debug("ingest: lldp polling disabled globally, dropping neighbors report", "device", report.DeviceID)
		return
	}
	if err := g.store.ReplaceDeviceNeighbors(ctx, report.DeviceID, report.Neighbors); err != nil {
		slog.Warn("ingest: replace device neighbors failed", "device", report.DeviceID, "err", err)
	}
}

// 编译期确认 Ingest 满足 Uploader 约定。
var _ collector.Uploader = (*Ingest)(nil)

// IngestStats 是内置 agent 统计的快照（ItemsCollected/Errors 为累计值，
// CycleValues 为上个统计周期的值数，取走时自动清零）。
type IngestStats struct {
	ItemsCollected int64
	CollectErrors  int64
	CycleValues    int64
	LastCollectAt  int64
}

// BuiltinStats 返回内置 agent 路径的采集统计并重置周期计数。
func (g *Ingest) BuiltinStats() IngestStats {
	return IngestStats{
		ItemsCollected: g.itemsCollected.Load(),
		CollectErrors:  g.collectErrors.Load(),
		CycleValues:    g.valuesThisCycle.Swap(0),
		LastCollectAt:  g.lastCollectAt.Load(),
	}
}
