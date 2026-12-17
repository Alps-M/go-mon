package storage

import (
	"context"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
)

// 设备 LLDP 邻居快照（整改 F-3）：agent 周期轮询整体上报，快照语义存储。

// ReplaceDeviceNeighbors 整体替换设备的邻居清单（事务内先删后插）。
// 上报空清单 = 设备支持 LLDP 但当前无邻居，同样清空旧快照。
func (s *Store) ReplaceDeviceNeighbors(ctx context.Context, deviceID int64, ns []domain.LLDPNeighbor) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: replace neighbors begin: %w", err)
	}
	defer tx.Rollback(ctx)

	if _, err := tx.Exec(ctx, `DELETE FROM device_neighbors WHERE device_id = $1`, deviceID); err != nil {
		return fmt.Errorf("storage: replace neighbors delete: %w", err)
	}
	if len(ns) > 0 {
		batch := &pgx.Batch{}
		for _, n := range ns {
			batch.Queue(`
				INSERT INTO device_neighbors
					(device_id, local_port, local_port_desc, chassis_id, port_id, port_desc, sys_name, sys_desc, mgmt_addr)
				VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
				deviceID, n.LocalPort, n.LocalPortDesc, n.ChassisID, n.PortID, n.PortDesc, n.SysName, n.SysDesc, n.MgmtAddr)
		}
		br := tx.SendBatch(ctx, batch)
		for range ns {
			if _, err := br.Exec(); err != nil {
				_ = br.Close()
				return fmt.Errorf("storage: replace neighbors insert: %w", err)
			}
		}
		if err := br.Close(); err != nil {
			return fmt.Errorf("storage: replace neighbors insert: %w", err)
		}
	}
	return tx.Commit(ctx)
}

// ListNeighborsForDevices 拉取多台设备的邻居清单（key = device_id），
// 供拓扑连线生成按图内设备批量查询。
func (s *Store) ListNeighborsForDevices(ctx context.Context, deviceIDs []int64) (map[int64][]domain.LLDPNeighbor, error) {
	out := make(map[int64][]domain.LLDPNeighbor, len(deviceIDs))
	if len(deviceIDs) == 0 {
		return out, nil
	}
	rows, err := s.pool.Query(ctx, `
		SELECT device_id, local_port, local_port_desc, chassis_id, port_id, port_desc, sys_name, sys_desc, mgmt_addr
		FROM device_neighbors WHERE device_id = ANY($1) ORDER BY id`, deviceIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: list neighbors: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var deviceID int64
		var n domain.LLDPNeighbor
		if err := rows.Scan(&deviceID, &n.LocalPort, &n.LocalPortDesc, &n.ChassisID, &n.PortID, &n.PortDesc, &n.SysName, &n.SysDesc, &n.MgmtAddr); err != nil {
			return nil, fmt.Errorf("storage: list neighbors scan: %w", err)
		}
		out[deviceID] = append(out[deviceID], n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("storage: list neighbors rows: %w", err)
	}
	return out, nil
}

// DeviceNeighborSnapshot 返回单台设备的邻居明细（按本地端口自然序排序）与快照时间
// （各行 updated_at 的最大值，同一快照整体替换故取值一致；无快照时返回零值时间）。
// 供设备详情页邻居视图（GET /api/devices/{id}/neighbors）使用。
func (s *Store) DeviceNeighborSnapshot(ctx context.Context, deviceID int64) ([]domain.LLDPNeighbor, time.Time, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT local_port, local_port_desc, chassis_id, port_id, port_desc, sys_name, sys_desc, mgmt_addr, updated_at
		FROM device_neighbors WHERE device_id = $1 ORDER BY local_port, id`, deviceID)
	if err != nil {
		return nil, time.Time{}, fmt.Errorf("storage: neighbor snapshot: %w", err)
	}
	defer rows.Close()
	out := []domain.LLDPNeighbor{}
	var snapAt time.Time
	for rows.Next() {
		var n domain.LLDPNeighbor
		var at time.Time
		if err := rows.Scan(&n.LocalPort, &n.LocalPortDesc, &n.ChassisID, &n.PortID, &n.PortDesc, &n.SysName, &n.SysDesc, &n.MgmtAddr, &at); err != nil {
			return nil, time.Time{}, fmt.Errorf("storage: neighbor snapshot scan: %w", err)
		}
		if at.After(snapAt) {
			snapAt = at
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, time.Time{}, fmt.Errorf("storage: neighbor snapshot rows: %w", err)
	}
	// 端口自然序重排：SQL 字典序会把 GE1/0/10 排到 GE1/0/2 前；
	// SliceStable 保证相同 local_port 的行维持查询的 id 序。
	sort.SliceStable(out, func(i, j int) bool { return naturalLess(out[i].LocalPort, out[j].LocalPort) })
	return out, snapAt, nil
}

// naturalLess 字符串自然序比较（数字段按数值比，其余按字节比）：
// "GE1/0/2" < "GE1/0/10"、纯数字端口 "26" < "100"；前导零等数值相同的段视为相等继续后移，
// 一串为另一串前缀时短者在前。
func naturalLess(a, b string) bool {
	ia, ib := 0, 0
	for ia < len(a) && ib < len(b) {
		ca, cb := a[ia], b[ib]
		if ca >= '0' && ca <= '9' && cb >= '0' && cb <= '9' {
			na, ja := scanNum(a, ia)
			nb, jb := scanNum(b, ib)
			if na != nb {
				return na < nb
			}
			ia, ib = ja, jb
			continue
		}
		if ca != cb {
			return ca < cb
		}
		ia++
		ib++
	}
	return len(a)-ia < len(b)-ib
}

// scanNum 从 s[i] 起读取完整数字段，返回数值（uint64，端口名数字段不会溢出）与段尾下标。
func scanNum(s string, i int) (uint64, int) {
	var v uint64
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		v = v*10 + uint64(s[i]-'0')
		i++
	}
	return v, i
}
