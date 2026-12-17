package storage

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// AgentDetail 是 agent 的完整记录（含 token 哈希，仅内部使用）。
type AgentDetail struct {
	Agent
	TokenHash string
}

// FindAgentByTokenHash 按令牌哈希查找 agent（WebSocket 认证入口）。
func (s *Store) FindAgentByTokenHash(ctx context.Context, tokenHash string) (Agent, error) {
	var a Agent
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, kind, region, status, host_monitor, host_interval_sec, version, device_count
		FROM agents WHERE token_hash = $1
	`, tokenHash).Scan(&a.ID, &a.Name, &a.Kind, &a.Region, &a.Status,
		&a.HostMonitor, &a.HostIntervalSec, &a.Version, &a.DeviceCount)
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("storage: find agent by token: %w", err)
	}
	return a, nil
}

// GetAgentByID 返回单个 agent 基本信息（编辑流程用），不存在返回 ErrNotFound。
func (s *Store) GetAgentByID(ctx context.Context, id int64) (Agent, error) {
	var a Agent
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, kind, region, status, host_monitor, host_interval_sec, version
		FROM agents WHERE id = $1
	`, id).Scan(&a.ID, &a.Name, &a.Kind, &a.Region, &a.Status,
		&a.HostMonitor, &a.HostIntervalSec, &a.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return Agent{}, ErrNotFound
	}
	if err != nil {
		return Agent{}, fmt.Errorf("storage: get agent by id: %w", err)
	}
	return a, nil
}

// UpdateAgentConfig 更新 agent 页面“编辑”表单的安全字段：
// region 仅远程 agent 可改（内置 agent 的名称/区域为展示语义），主机自监控
// 开关与间隔两类 agent 皆可改。
func (s *Store) UpdateAgentConfig(ctx context.Context, id int64, region string, hostMonitor bool, hostIntervalSec int) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents SET
		   region = CASE WHEN kind <> 'builtin' THEN $2 ELSE region END,
		   host_monitor = $3,
		   host_interval_sec = $4
		WHERE id = $1
	`, id, region, hostMonitor, hostIntervalSec)
	if err != nil {
		return fmt.Errorf("storage: update agent config: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateAgent 注册远程 agent 并写入令牌哈希，返回 ID。
func (s *Store) CreateAgent(ctx context.Context, name, region, tokenHash string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO agents (name, kind, region, token_hash, status)
		VALUES ($1, 'websocket', $2, $3, 'offline') RETURNING id
	`, name, region, tokenHash).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create agent: %w", err)
	}
	return id, nil
}

// DeleteAgent 删除 agent；仍有设备挂载时拒绝（返回带设备名的错误由调用方包装）。
func (s *Store) DeleteAgent(ctx context.Context, id int64) error {
	var deviceName string
	err := s.pool.QueryRow(ctx, `
		SELECT d.name FROM devices d WHERE d.agent_id = $1 LIMIT 1
	`, id).Scan(&deviceName)
	if err == nil {
		return fmt.Errorf("storage: agent still has device %q attached", deviceName)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return fmt.Errorf("storage: check agent devices: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM agents WHERE id = $1 AND kind <> 'builtin'`, id)
	if err != nil {
		return fmt.Errorf("storage: delete agent: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAgentOnline 标记 agent 在线并记录版本与能力声明（capabilities 逗号分隔）。
func (s *Store) SetAgentOnline(ctx context.Context, id int64, version, capabilities string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET status = 'online', version = $2, capabilities = $3, last_heartbeat = now() WHERE id = $1
	`, id, version, capabilities)
	if err != nil {
		return fmt.Errorf("storage: set agent online: %w", err)
	}
	return nil
}

// SetAgentOffline 标记 agent 离线。
func (s *Store) SetAgentOffline(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET status = 'offline' WHERE id = $1
	`, id)
	if err != nil {
		return fmt.Errorf("storage: set agent offline: %w", err)
	}
	return nil
}

// UpdateAgentHeartbeat 刷新心跳时间。
func (s *Store) UpdateAgentHeartbeat(ctx context.Context, id int64) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET last_heartbeat = now() WHERE id = $1
	`, id)
	if err != nil {
		return fmt.Errorf("storage: update agent heartbeat: %w", err)
	}
	return nil
}

// UpdateAgentStats 写入 agent 定期上报的运行统计。
func (s *Store) UpdateAgentStats(ctx context.Context, id int64,
	seriesCount int, itemsCollected int64, valuesPerSec float64,
	queueSize int, memAllocMB float64, goroutines int,
	collectErrors int64, lastCollectAt int64, uptimeSec int64,
	spoolSizeKB float64, spoolEarliestAt int64,
) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agents SET
			series_count = $2, items_collected = $3, values_per_sec = $4,
			queue_size = $5, mem_alloc_mb = $6, goroutines = $7,
			collect_errors = $8, last_collect_at = $9, uptime_sec = $10,
			spool_size_kb = $11, spool_earliest_at = $12, stats_at = now()
		WHERE id = $1
	`, id, seriesCount, itemsCollected, valuesPerSec,
		queueSize, memAllocMB, goroutines,
		collectErrors, lastCollectAt, uptimeSec,
		spoolSizeKB, spoolEarliestAt)
	if err != nil {
		return fmt.Errorf("storage: update agent stats: %w", err)
	}
	return nil
}

// ListOfflineAgentIDs 返回心跳超时的在线 agent（心跳超过 staleAfter）。
func (s *Store) ListStaleOnlineAgents(ctx context.Context, staleAfterSeconds int) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM agents
		WHERE status = 'online'
		  AND last_heartbeat < now() - make_interval(secs => $1)
	`, staleAfterSeconds)
	if err != nil {
		return nil, fmt.Errorf("storage: list stale agents: %w", err)
	}
	defer rows.Close()

	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("storage: scan stale agent: %w", err)
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// RegisterAgent 以名称幂等注册 agent（Beszel 式自注册）：
// 已存在同名记录则轮换令牌并更新版本/地址，不存在则创建。返回 agent ID。
func (s *Store) RegisterAgent(ctx context.Context, name, region, tokenHash, version, addr string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		INSERT INTO agents (name, kind, region, token_hash, version, addr, status)
		VALUES ($1, 'websocket', $2, $3, $4, $5, 'online')
		ON CONFLICT (name) DO UPDATE
		SET token_hash = EXCLUDED.token_hash, version = EXCLUDED.version,
		    addr = EXCLUDED.addr, status = 'online', last_heartbeat = now()
		RETURNING id
	`, name, region, tokenHash, version, addr).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: register agent: %w", err)
	}
	return id, nil
}

// RotateAgentToken 轮换 agent 令牌（写入新哈希，旧令牌立即失效）。
func (s *Store) RotateAgentToken(ctx context.Context, id int64, tokenHash string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE agents SET token_hash = $2 WHERE id = $1
	`, id, tokenHash)
	if err != nil {
		return fmt.Errorf("storage: rotate agent token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetAgentAddr 记录 agent 出站连接的对端地址。
func (s *Store) SetAgentAddr(ctx context.Context, id int64, addr string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agents SET addr = $2 WHERE id = $1`, id, addr)
	if err != nil {
		return fmt.Errorf("storage: set agent addr: %w", err)
	}
	return nil
}

// SetAgentDevicesUnreachable 将指定 agent 的全部设备状态置为 unreachable。
// agent 断连或心跳超时时调用。状态实际变化的设备会写入状态历史。
func (s *Store) SetAgentDevicesUnreachable(ctx context.Context, agentID int64) error {
	rows, err := s.pool.Query(ctx, `
		UPDATE devices SET status = 'unreachable', last_error = 'agent offline', updated_at = now()
		WHERE agent_id = $1 AND status != 'unreachable'
		RETURNING id
	`, agentID)
	if err != nil {
		return fmt.Errorf("storage: set agent devices unreachable: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return fmt.Errorf("storage: scan agent devices unreachable: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return fmt.Errorf("storage: iterate agent devices unreachable: %w", err)
	}
	for _, id := range ids {
		if _, err := s.pool.Exec(ctx, `
		INSERT INTO device_status_history (device_id, status, at) VALUES ($1, 'unreachable', now())
		`, id); err != nil {
			return fmt.Errorf("storage: insert device status history: %w", err)
		}
	}
	return nil
}
