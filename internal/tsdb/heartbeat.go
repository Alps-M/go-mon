package tsdb

// heartbeat.go：设备在线心跳。hub 内置心跳任务按固定周期为每台设备写入
// 内置指标 d{id}/_heartbeat/up（available→1 / unreachable→0 / unknown→跳过），
// 复用现有采集存储管线（samples 表 + cagg 连续聚合），供设备在线热图查询。
// 不进采集计划 → 无热窗口 DELETE，raw 数据由保留策略兜底清理。

import (
	"context"
	"log/slog"
	"strconv"
	"time"

	"go-mon/internal/domain"
)

// HeartbeatKey 返回设备在线心跳的 series key。
// _heartbeat 为保留组名（模板组不允许该命名冲突面），与采集指标隔离。
func HeartbeatKey(deviceID int64) string {
	return "d" + strconv.FormatInt(deviceID, 10) + "/_heartbeat/up"
}

// DeviceStates 提供当前全部设备及其状态（由 main 用 storage.Store.ListDevices 适配）。
type DeviceStates func(ctx context.Context) ([]domain.Device, error)

// RunHeartbeatLoop 周期记录设备在线状态，直到 ctx 取消。
// 同一轮次所有样本共用轮次开始时间戳，保证桶内对齐；
// 设备列表获取失败记 WARN 并跳过本轮（不写任何点）。
func RunHeartbeatLoop(ctx context.Context, store *Store, interval time.Duration, statesFn DeviceStates) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			writeHeartbeat(ctx, store, statesFn)
		}
	}
}

// writeHeartbeat 执行一轮心跳写入。时间戳统一取轮次开始时间。
func writeHeartbeat(ctx context.Context, store *Store, statesFn DeviceStates) {
	now := time.Now()
	devices, err := statesFn(ctx)
	if err != nil {
		slog.Warn("tsdb: heartbeat list devices failed, round skipped", "err", err)
		return
	}
	for _, d := range devices {
		var v float64
		switch d.Status {
		case domain.DeviceAvailable:
			v = 1
		case domain.DeviceUnreachable:
			v = 0
		default: // unknown：尚未完成首次探测，不写点（热图显示灰格）
			continue
		}
		if err := store.Add(domain.Sample{
			SeriesKey: HeartbeatKey(d.ID),
			Kind:      domain.SampleNumeric,
			TS:        now,
			Value:     v,
		}); err != nil {
			slog.Warn("tsdb: heartbeat add sample failed", "device", d.ID, "err", err)
		}
	}
}
