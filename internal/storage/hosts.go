package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"strings"

	"go-mon/internal/domain"
)

// hostLayoutItem 对齐前端网格 item（{i: "卡名|类型", x, y, w, h}，
// minW/minH 由前端按卡片类型补齐）。值与 DeviceDetail.vue CARD_SIZES 一致。
type hostLayoutItem struct {
	I string `json:"i"`
	X int    `json:"x"`
	Y int    `json:"y"`
	W int    `json:"w"`
	H int    `json:"h"`
}

// hostDefaultLayout 返回主机设备的出厂默认布局（Beszel 面板式，v2）：
// 设备信息置顶 → CPU/内存/负载/系统指标卡一排（重点先行）→ 系统信息 →
// CPU/内存 · 磁盘/网络汇总双列图 → 网卡吞吐全宽图 → 四张表格全宽（文件系统/
// 网络接口/进程/容器）。次要的磁盘 IO/温度图与在线热图已从内置模板移除，
// 布局不再包含（避免 syncLayout 把它们当新卡流式追加）。
// 坐标为显式常量（12 列网格；统计卡行高 5、图表行高 14、表格 10），
// 卡名与内置 host-monitor 模板 cards 一一对应（front 端 key = "卡名|类型"）。
func hostDefaultLayout() []hostLayoutItem {
	return []hostLayoutItem{
		{I: "设备信息|device", X: 0, Y: 0, W: 12, H: 3},
		{I: "CPU|stat", X: 0, Y: 3, W: 3, H: 4},
		{I: "内存|stat", X: 3, Y: 3, W: 3, H: 4},
		{I: "负载|stat", X: 6, Y: 3, W: 3, H: 4},
		{I: "系统|stat", X: 9, Y: 3, W: 3, H: 4},
		{I: "系统信息|sysinfo", X: 0, Y: 7, W: 12, H: 6},
		{I: "CPU 使用率|chart", X: 0, Y: 13, W: 6, H: 11},
		{I: "内存用量|chart", X: 6, Y: 13, W: 6, H: 11},
		{I: "磁盘用量|chart", X: 0, Y: 24, W: 6, H: 11},
		{I: "磁盘 IO|chart", X: 6, Y: 24, W: 6, H: 11},
		{I: "网络汇总|chart", X: 0, Y: 35, W: 6, H: 11},
		{I: "网络吞吐|chart", X: 6, Y: 35, W: 6, H: 11},
		{I: "文件系统|table", X: 0, Y: 46, W: 12, H: 10},
		{I: "网络接口|table", X: 0, Y: 56, W: 12, H: 10},
		{I: "进程|table", X: 0, Y: 66, W: 12, H: 10},
		{I: "容器|table", X: 0, Y: 76, W: 12, H: 10},
	}
}

// hostDefaultLayoutJSON 序列化主机默认布局（失败返回 nil 尽力而为）。
func hostDefaultLayoutJSON() []byte {
	b, err := json.Marshal(hostDefaultLayout())
	if err != nil {
		return nil
	}
	return b
}

// hostTemplateID 按 template 字段查 kind=host 模板（未同步出模板则返回 0）。
func (s *Store) hostTemplateID(ctx context.Context, templateKey string) (int64, error) {
	if strings.TrimSpace(templateKey) == "" {
		return 0, nil
	}
	var id int64
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM templates WHERE kind = 'host' AND name = $1 LIMIT 1
	`, templateKey).Scan(&id)
	if errors.Is(err, pgxNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("storage: lookup host template: %w", err)
	}
	return id, nil
}

// EnsureHostDevice 幂等创建/更新 agent 的主机自监控设备（每台 agent 至多一台，
// 唯一索引 devices_host_agent_uniq_idx 兜底）。
// 模板形态（0029 起）：主机卡片/触发器由内置 host-monitor 采集模板（kind=host）
// 承载，创建时绑定该模板并播种 Beszel 式默认卡片布局；已存在时仅地址对齐、
// 绑定缺失补绑、默认布局缺失补种，用户自定义的模板绑定/布局/命名不动。
func (s *Store) EnsureHostDevice(ctx context.Context, agentID int64, name, address, templateKey string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM devices WHERE agent_id = $1 AND kind = 'host'
	`, agentID).Scan(&id)
	hostTmplID, err2 := s.hostTemplateID(ctx, templateKey)
	if err2 != nil {
		return 0, err2
	}

	if err == nil {
		// 已存在：地址变更对齐（主机改名/迁移场景）。
		if _, err := s.pool.Exec(ctx, `
			UPDATE devices SET host = $2, updated_at = now() WHERE id = $1
		`, id, address); err != nil {
			return 0, fmt.Errorf("storage: update host device: %w", err)
		}
		// 模板绑定缺失（空数组）时补绑内置主机模板；已绑（含用户自定义）不覆盖。
		if hostTmplID > 0 {
			if _, err := s.pool.Exec(ctx, `
				UPDATE devices SET template_ids = $2
				WHERE id = $1 AND COALESCE(cardinality(template_ids), 0) = 0
			`, id, []int64{hostTmplID}); err != nil {
				return 0, fmt.Errorf("storage: rebind host template: %w", err)
			}
		}
		// 出厂默认布局缺失时补种。
		if layoutJSON := hostDefaultLayoutJSON(); layoutJSON != nil {
			if _, err := s.pool.Exec(ctx, `
				UPDATE devices SET default_card_layout = $2
				WHERE id = $1 AND default_card_layout IS NULL
			`, id, layoutJSON); err != nil {
				return 0, fmt.Errorf("storage: seed host default layout: %w", err)
			}
		}
		return id, nil
	}
	if !errors.Is(err, pgxNoRows) {
		return 0, fmt.Errorf("storage: lookup host device: %w", err)
	}

	name = strings.TrimSpace(name)
	if name == "" {
		name = "host-" + fmt.Sprint(agentID)
	}
	layoutJSON := hostDefaultLayoutJSON()
	tmplIDs := []int64{}
	if hostTmplID > 0 {
		tmplIDs = []int64{hostTmplID}
	}
	var cardTemplateID *int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO devices (name, kind, host, port, agent_id, group_id, card_template_id, template_ids, snmp_auth, macros, default_card_layout, card_auto_size)
		VALUES ($1, 'host', $2, 0, $3, NULL, $4, $5,
		        '{"version":"2c","community":"host"}'::jsonb, '{}'::jsonb, $6, TRUE)
		RETURNING id
	`, name, address, agentID, cardTemplateID, tmplIDs, layoutJSON).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create host device: %w", err)
	}
	log.Printf("storage: created host device %q (id %d, agent %d, template %d)", name, id, agentID, hostTmplID)
	return id, nil
}

// SetHostDeviceStatus 将 agent 名下 host 设备置为指定状态。
// 主机采集经 agent 页面关闭时置 unknown（采集停止，实时/阈值通道均静止），
// 重新开启后 hostmon 首轮采集即回 available。
func (s *Store) SetHostDeviceStatus(ctx context.Context, agentID int64, status domain.DeviceStatus) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE devices SET status = $2, updated_at = now()
		WHERE agent_id = $1 AND kind = 'host'
	`, agentID, string(status))
	if err != nil {
		return fmt.Errorf("storage: set host device status: %w", err)
	}
	_ = tag
	return nil
}

// UpdateDeviceSysInfo 写入 host 设备的静态系统信息（hello/sysinfo 路径刷新；
// 内核升级等变更在 agent 重连时对齐）。si 为 nil 时清空该设备的 sys_info。
func (s *Store) UpdateDeviceSysInfo(ctx context.Context, deviceID int64, si *domain.HostSysInfo) error {
	if si == nil {
		if _, err := s.pool.Exec(ctx, `
			UPDATE devices SET sys_info = NULL, updated_at = now() WHERE id = $1
		`, deviceID); err != nil {
			return fmt.Errorf("storage: clear device sys_info: %w", err)
		}
		return nil
	}
	b, err := json.Marshal(si)
	if err != nil {
		return fmt.Errorf("storage: encode sys_info for device %d: %w", deviceID, err)
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE devices SET sys_info = $2, updated_at = now() WHERE id = $1
	`, deviceID, b); err != nil {
		return fmt.Errorf("storage: update device sys_info: %w", err)
	}
	return nil
}

// ListHostDeviceIDs 返回全部主机自监控设备的 ID（内置 agent 的 hostmon 使用）。
func (s *Store) ListHostDeviceIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM devices WHERE kind = 'host' ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list host device ids: %w", err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}
