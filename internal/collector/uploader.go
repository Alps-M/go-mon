package collector

import (
	"context"

	"go-mon/internal/proto"
)

// Uploader 是采集结果的出口。内置 agent 由 hub ingest 直连实现；
// M2 的远程 agent 经 WebSocket / SSH 通道转发同一接口。
type Uploader interface {
	// SubmitSamples 提交批量时序样本（实现需自行缓冲，不得阻塞采集轮）。
	SubmitSamples(ctx context.Context, batch proto.SampleBatch)
	// SubmitRealtime 提交设备实时状态与最新值。
	SubmitRealtime(ctx context.Context, update proto.RealtimeUpdate)
	// SubmitInstances 上报某 metric group 当轮发现的全量实例。
	SubmitInstances(ctx context.Context, set proto.InstanceSet)
	// SubmitNeighbors 上报 LLDP 邻居快照（整体替换语义，整改 F-3）。
	SubmitNeighbors(ctx context.Context, report proto.NeighborsReport)
}
