package storage

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// EnsureBuiltinAgent 确保内置 agent 记录存在并返回其 ID。
// 身份按 kind='builtin' 识别（设备归属、统计更新的真正判据）：
// 已有记录时同步更新名称（支持经 GOMON_BUILTIN_AGENT_NAME 改名，不产生孤儿行），
// 无记录时插入。远程 agent 注册不经过此路径。
func (s *Store) EnsureBuiltinAgent(ctx context.Context, name string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		UPDATE agents SET name = $1, status = 'online' WHERE kind = 'builtin' RETURNING id
	`, name).Scan(&id)
	if err == nil {
		return id, nil
	}
	if err != pgx.ErrNoRows {
		return 0, fmt.Errorf("storage: update builtin agent: %w", err)
	}
	err = s.pool.QueryRow(ctx, `
		INSERT INTO agents (name, kind, status) VALUES ($1, 'builtin', 'online') RETURNING id
	`, name).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: insert builtin agent: %w", err)
	}
	return id, nil
}

// Agent 是 agent 记录的 API 视图（含运行统计字段）。
type Agent struct {
	ID     int64  `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Region string `json:"region"`
	Status string `json:"status"`
	// HostMonitor 是主机自监控页面开关（agent 页“编辑”表单可改），
	// 决定 hello 时是否创建 host 设备与 MsgHostCtl 指令内容。
	HostMonitor bool `json:"host_monitor"`
	// HostIntervalSec 是主机采集间隔（秒），0 = 沿用全局默认（15s）。
	HostIntervalSec int    `json:"host_interval_sec"`
	Version         string `json:"version"`
	// Capabilities 是 agent hello 自声明的能力（逗号分隔，如 "upgrade"），
	// hub 升级指令下发前据此前置校验（F-7）；空 = 旧版 agent 无能力协商。
	Capabilities  string     `json:"capabilities"`
	Addr          string     `json:"addr"`
	DeviceCount   int        `json:"device_count"`
	LastHeartbeat *time.Time `json:"last_heartbeat"`
	// 运行统计（agent 每 30 秒上报）
	SeriesCount     int        `json:"series_count"`
	ItemsCollected  int64      `json:"items_collected"`
	ValuesPerSec    float64    `json:"values_per_sec"`
	QueueSize       int        `json:"queue_size"`
	MemAllocMB      float64    `json:"mem_alloc_mb"`
	Goroutines      int        `json:"goroutines"`
	CollectErrors   int64      `json:"collect_errors"`
	LastCollectAt   int64      `json:"last_collect_at"`
	UptimeSec       int64      `json:"uptime_sec"`
	SpoolSizeKB     float64    `json:"spool_size_kb"`
	SpoolEarliestAt int64      `json:"spool_earliest_at"`
	StatsAt         *time.Time `json:"stats_at"`
}

// ListAgents 返回全部 agent 记录（device_count 为实际挂载设备数，含运行统计）。
// 内置 agent 负责未分配设备（agent_id IS NULL），计数时纳入。
func (s *Store) ListAgents(ctx context.Context) ([]Agent, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.name, a.kind, a.region, a.status, a.host_monitor, a.host_interval_sec,
		       a.version, a.capabilities, a.addr,
		       (SELECT count(*) FROM devices d
		        WHERE d.agent_id = a.id OR (a.kind = 'builtin' AND d.agent_id IS NULL)),
		       a.last_heartbeat,
		       a.series_count, a.items_collected, a.values_per_sec,
		       a.queue_size, a.mem_alloc_mb, a.goroutines,
		       a.collect_errors, a.last_collect_at, a.uptime_sec,
		       a.spool_size_kb, a.spool_earliest_at, a.stats_at
		FROM agents a ORDER BY a.id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list agents: %w", err)
	}
	defer rows.Close()

	var out []Agent
	for rows.Next() {
		var a Agent
		if err := rows.Scan(&a.ID, &a.Name, &a.Kind, &a.Region, &a.Status, &a.HostMonitor, &a.HostIntervalSec,
			&a.Version, &a.Capabilities, &a.Addr,
			&a.DeviceCount, &a.LastHeartbeat,
			&a.SeriesCount, &a.ItemsCollected, &a.ValuesPerSec,
			&a.QueueSize, &a.MemAllocMB, &a.Goroutines,
			&a.CollectErrors, &a.LastCollectAt, &a.UptimeSec,
			&a.SpoolSizeKB, &a.SpoolEarliestAt, &a.StatsAt); err != nil {
			return nil, fmt.Errorf("storage: scan agent: %w", err)
		}
		out = append(out, a)
	}
	return out, rows.Err()
}
