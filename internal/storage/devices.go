package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
	"go-mon/internal/secret"
)

// ErrNotFound 表示请求的记录不存在。
var ErrNotFound = errors.New("storage: record not found")

// ErrDuplicate 表示唯一约束冲突（如名称重复）。
var ErrDuplicate = errors.New("storage: duplicate record")

// macroSysName 是设备名称模板的内置宏：展开为设备 sysName（system 组采集文本值）。
// 存储层始终保存模板原文，读路径按需展开（sysName 未采到时回退 host 显示）。
const macroSysName = "{$SYS_NAME}"

// DeviceInput 是创建/更新设备的载荷。
type DeviceInput struct {
	Name           string
	Host           string
	Port           int
	AgentID        *int64
	GroupID        *int64
	CardTemplateID *int64
	TemplateIDs    []int64
	Auth           domain.SNMPAuth
	Macros         map[string]string // 设备级宏（nil = 清空）
	CardAutoSize   bool              // 详情页卡片内容自适应高度开关
	LLDPEnabled    bool              // 设备级 LLDP 邻居采集开关（与全局开关两级联动）
}

// ListDevices 返回全部设备（community 已解密，附带分组名）。
// 名称含内置宏 {$SYS_NAME} 时按采集到的 sysName 展开（未采到回退 host）。
func (s *Store) ListDevices(ctx context.Context) ([]domain.Device, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT d.id, d.name, d.kind, d.host, d.port, d.agent_id, d.group_id, d.card_template_id, d.template_ids,
		       d.snmp_auth, d.status, d.last_seen, d.last_error, d.created_at, d.updated_at,
		       COALESCE(g.name, ''), COALESCE(a.name, ''), d.macros, d.sys_info, d.card_auto_size, d.lldp_enabled, sn.text_value
		FROM devices d
		LEFT JOIN device_groups g ON g.id = d.group_id
		LEFT JOIN agents a ON a.id = d.agent_id
		LEFT JOIN LATERAL (
			SELECT cv.text_value FROM current_value cv
			WHERE cv.device_id = d.id AND cv.series_key = 'd' || d.id::text || '/system/sysName'
			LIMIT 1
		) sn ON true
		ORDER BY d.id
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list devices: %w", err)
	}
	defer rows.Close()

	var devices []domain.Device
	for rows.Next() {
		d, err := s.scanDevice(rows)
		if err != nil {
			return nil, err
		}
		devices = append(devices, d)
	}
	return devices, rows.Err()
}

// GetDevice 返回单台设备；不存在时返回 ErrNotFound。
// 名称含内置宏 {$SYS_NAME} 时按采集到的 sysName 展开（未采到回退 host）。
func (s *Store) GetDevice(ctx context.Context, id int64) (domain.Device, error) {
	row := s.pool.QueryRow(ctx, `
		SELECT d.id, d.name, d.kind, d.host, d.port, d.agent_id, d.group_id, d.card_template_id, d.template_ids,
		       d.snmp_auth, d.status, d.last_seen, d.last_error, d.created_at, d.updated_at,
		       COALESCE(g.name, ''), COALESCE(a.name, ''), d.macros, d.sys_info, d.card_auto_size, d.lldp_enabled, sn.text_value
		FROM devices d
		LEFT JOIN device_groups g ON g.id = d.group_id
		LEFT JOIN agents a ON a.id = d.agent_id
		LEFT JOIN LATERAL (
			SELECT cv.text_value FROM current_value cv
			WHERE cv.device_id = d.id AND cv.series_key = 'd' || d.id::text || '/system/sysName'
			LIMIT 1
		) sn ON true
		WHERE d.id = $1
	`, id)
	d, err := s.scanDevice(row)
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.Device{}, ErrNotFound
	}
	return d, err
}

type rowScanner interface {
	Scan(dest ...any) error
}

func (s *Store) scanDevice(row rowScanner) (domain.Device, error) {
	var (
		d              domain.Device
		authBytes      []byte
		macrosBytes    []byte
		groupID        *int64
		cardTemplateID *int64
		groupName      string
		agentName      string
		sysInfoBytes   []byte  // devices.sys_info：host 设备静态系统信息
		sysNameVal     *string // current_value 里的 sysName 文本值（名称宏展开用）
		kindStr        string
	)
	if err := row.Scan(&d.ID, &d.Name, &kindStr, &d.Host, &d.Port, &d.AgentID, &groupID, &cardTemplateID,
		&d.TemplateIDs, &authBytes, &d.Status, &d.LastSeen, &d.LastError,
		&d.CreatedAt, &d.UpdatedAt, &groupName, &agentName, &macrosBytes, &sysInfoBytes, &d.CardAutoSize, &d.LLDPEnabled, &sysNameVal); err != nil {
		return d, fmt.Errorf("storage: scan device: %w", err)
	}
	// 名称内置宏展开：{$SYS_NAME} → 采集到的 sysName；未采到时回退 host 显示。
	// NameTemplate 保留模板原文供编辑表单还原。
	d.NameTemplate = d.Name
	if strings.Contains(d.Name, macroSysName) {
		repl := d.Host
		if sysNameVal != nil && strings.TrimSpace(*sysNameVal) != "" {
			repl = strings.TrimSpace(*sysNameVal)
		}
		d.Name = strings.ReplaceAll(d.Name, macroSysName, repl)
	}
	if len(macrosBytes) > 0 {
		if err := json.Unmarshal(macrosBytes, &d.Macros); err != nil {
			return d, fmt.Errorf("storage: decode macros for device %d: %w", d.ID, err)
		}
	}
	if kindStr == "" {
		kindStr = domain.DeviceKindSNMP
	}
	d.Kind = kindStr
	d.GroupID = groupID
	d.GroupName = groupName
	d.AgentName = agentName
	if len(sysInfoBytes) > 0 {
		si := new(domain.HostSysInfo)
		if err := json.Unmarshal(sysInfoBytes, si); err != nil {
			return d, fmt.Errorf("storage: decode sys_info for device %d: %w", d.ID, err)
		}
		d.SysInfo = si
	}
	d.CardTemplateID = cardTemplateID
	if len(authBytes) > 0 {
		var stored domain.SNMPAuth
		if err := json.Unmarshal(authBytes, &stored); err != nil {
			return d, fmt.Errorf("storage: decode snmp_auth for device %d: %w", d.ID, err)
		}
		auth, err := s.decryptAuth(stored)
		if err != nil {
			return d, err
		}
		d.Auth = auth
		d.AuthVersion = stored.Version
		d.AuthSet = auth.Community != "" || auth.V3.UserName != ""
		d.V3User, d.V3SecurityLevel = auth.V3.UserName, auth.V3.SecurityLevel
		d.V3AuthProto, d.V3PrivProto, d.V3ContextName = auth.V3.AuthProto, auth.V3.PrivProto, auth.V3.ContextName
		// 凭据明文回显（登录会话内可见，编辑表单直接展示当前值）
		d.AuthCommunity = auth.Community
		d.V3AuthPass = auth.V3.AuthPass
		d.V3PrivPass = auth.V3.PrivPass
	}
	return d, nil
}

// encryptAuth 组装加密后的 snmp_auth JSONB：
// v2c 加密 community；v3 加密认证/加密口令（各自 enc:v1: 前缀密文）。
func (s *Store) encryptAuth(auth domain.SNMPAuth) ([]byte, error) {
	stored := domain.SNMPAuth{Version: auth.Version}
	switch auth.Version {
	case domain.SNMPVersion2c:
		enc, err := s.cipher.Encrypt(auth.Community)
		if err != nil {
			return nil, fmt.Errorf("storage: encrypt community: %w", err)
		}
		stored.Community = enc
	case domain.SNMPVersion3:
		v3 := auth.V3
		authEnc, err := s.cipher.Encrypt(v3.AuthPass)
		if err != nil {
			return nil, fmt.Errorf("storage: encrypt auth passphrase: %w", err)
		}
		privEnc, err := s.cipher.Encrypt(v3.PrivPass)
		if err != nil {
			return nil, fmt.Errorf("storage: encrypt privacy passphrase: %w", err)
		}
		v3.AuthPass, v3.PrivPass = authEnc, privEnc
		stored.V3 = v3
	}
	payload, err := json.Marshal(stored)
	if err != nil {
		return nil, fmt.Errorf("storage: encode snmp_auth: %w", err)
	}
	return payload, nil
}

// decryptAuth 解密 snmp_auth JSONB 中的凭据（兼容明文历史数据）。
func (s *Store) decryptAuth(stored domain.SNMPAuth) (domain.SNMPAuth, error) {
	out := domain.SNMPAuth{Version: stored.Version}
	switch stored.Version {
	case domain.SNMPVersion2c:
		plain, err := s.decryptSecret(stored.Community)
		if err != nil {
			return out, err
		}
		out.Community = plain
	case domain.SNMPVersion3:
		v3 := stored.V3
		authPass, err := s.decryptSecret(v3.AuthPass)
		if err != nil {
			return out, err
		}
		privPass, err := s.decryptSecret(v3.PrivPass)
		if err != nil {
			return out, err
		}
		v3.AuthPass, v3.PrivPass = authPass, privPass
		out.V3 = v3
	}
	return out, nil
}

func (s *Store) decryptSecret(value string) (string, error) {
	if value == "" {
		return "", nil
	}
	plain, err := s.cipher.Decrypt(value)
	if err != nil && !errors.Is(err, secret.ErrNotCiphertext) {
		return "", fmt.Errorf("storage: decrypt secret: %w", err)
	}
	return plain, nil
}

// CreateDevice 插入设备并返回 ID。
// 名称为空时存内置宏 {$SYS_NAME}：设备可正常采集与显示（读路径展开，
// sysName 未采到前显示 host），首轮拿到 sysName 后由 AutoRenameDevice 展开固化。
func (s *Store) CreateDevice(ctx context.Context, in DeviceInput) (int64, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = "{$SYS_NAME}"
	}
	authJSON, err := s.encryptAuth(normalizeAuth(in.Auth))
	if err != nil {
		return 0, err
	}
	macros := in.Macros
	if macros == nil {
		macros = map[string]string{} // nil map 会违反 jsonb NOT NULL 约束
	}
	templateIDs := in.TemplateIDs
	if templateIDs == nil {
		templateIDs = []int64{} // nil slice 会违反 NOT NULL 约束（无模板设备合法，只是不采集）
	}
	var id int64
	err = s.pool.QueryRow(ctx, `
		INSERT INTO devices (name, host, port, agent_id, group_id, card_template_id, template_ids, snmp_auth, macros, card_auto_size, lldp_enabled)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING id
	`, name, in.Host, in.Port, in.AgentID, in.GroupID, in.CardTemplateID, templateIDs, authJSON, macros, in.CardAutoSize, in.LLDPEnabled).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("storage: create device: %w", err)
	}
	return id, nil
}

// UpdateDevice 更新设备可编辑字段。
func (s *Store) UpdateDevice(ctx context.Context, id int64, in DeviceInput) error {
	authJSON, err := s.encryptAuth(normalizeAuth(in.Auth))
	if err != nil {
		return err
	}
	macros := in.Macros
	if macros == nil {
		macros = map[string]string{} // nil map 会违反 jsonb NOT NULL 约束
	}
	templateIDs := in.TemplateIDs
	if templateIDs == nil {
		templateIDs = []int64{} // nil slice 会违反 NOT NULL 约束
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE devices SET name=$2, host=$3, port=$4, agent_id=$5, group_id=$6,
		                   card_template_id=$7, template_ids=$8, snmp_auth=$9, macros=$10,
		                   card_auto_size=$11, lldp_enabled=$12, updated_at=now()
		WHERE id=$1
	`, id, in.Name, in.Host, in.Port, in.AgentID, in.GroupID, in.CardTemplateID, templateIDs, authJSON, macros, in.CardAutoSize, in.LLDPEnabled)
	if err != nil {
		return fmt.Errorf("storage: update device: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ListDeviceIDs 返回全部有效设备 ID（agent 补传缓冲时过滤已删除设备用）。
func (s *Store) ListDeviceIDs(ctx context.Context) ([]int64, error) {
	rows, err := s.pool.Query(ctx, `SELECT id FROM devices ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("storage: list device ids: %w", err)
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

// DeleteDevice 删除设备及其全部指标数据（实例、实时值、时序 chunk）。
func (s *Store) DeleteDevice(ctx context.Context, id int64) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM devices WHERE id=$1`, id)
	if err != nil {
		return fmt.Errorf("storage: delete device: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	// 告警记录（活跃问题与历史）随设备删除，不在历史视图残留孤儿记录。
	if _, err := s.pool.Exec(ctx, `DELETE FROM alert_events WHERE device_id=$1`, id); err != nil {
		return fmt.Errorf("storage: cleanup alert events: %w", err)
	}
	// 实例随 devices 级联删除；实时值与时序 chunk 按 series 前缀清理。
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM current_value WHERE device_id=$1
	`, id); err != nil {
		return fmt.Errorf("storage: cleanup current values: %w", err)
	}
	if _, err := s.pool.Exec(ctx, `
		DELETE FROM samples WHERE series_key LIKE 'd' || $1::text || '/%'
	`, strconv.FormatInt(id, 10)); err != nil {
		return fmt.Errorf("storage: cleanup samples: %w", err)
	}
	return nil
}

// PurgeOrphanDeviceData 清理设备已不存在时的全部遗留数据，hub 启动时调用一次，
// 幂等——正常运行路径已随设备删除联动清理（DeleteDevice）。覆盖三类残留：
//   - current_value：告警引擎按其枚举 series，残留会导致对已删设备反复评估
//     （事件每轮创建/恢复），引发通知轰炸——这是通知 Spam 的主要来源；
//   - samples / alert_events：图表查询与历史视图的孤儿数据。
func (s *Store) PurgeOrphanDeviceData(ctx context.Context) (int64, error) {
	// 收集孤儿设备 id（current_value / alert_events 两个残留入口的并集；
	// samples 无 device_id 列，按 series 前缀 'd{id}/%' 清理）
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT device_id FROM (
			SELECT device_id FROM current_value
			UNION SELECT device_id FROM alert_events
		) t
		WHERE device_id IS NOT NULL
		  AND NOT EXISTS (SELECT 1 FROM devices d WHERE d.id = t.device_id)
	`)
	if err != nil {
		return 0, fmt.Errorf("storage: purge orphan device data collect ids: %w", err)
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, fmt.Errorf("storage: purge orphan device data scan: %w", err)
		}
		ids = append(ids, id)
	}
	rows.Close()

	var total int64
	for _, id := range ids {
		prefix := "d" + strconv.FormatInt(id, 10) + "/%"
		// 注意：samples 前缀匹配必须传字符串参数——'d'||$1::text 会让 pgx 把
		// int64 按 text 编码直接报错（cannot find encode plan），导致清理中断。
		for _, item := range []struct {
			q   string
			arg any
		}{
			{`DELETE FROM current_value WHERE device_id=$1`, id},
			{`DELETE FROM samples WHERE series_key LIKE $1`, prefix},
			{`DELETE FROM alert_events WHERE device_id=$1`, id},
		} {
			tag, err := s.pool.Exec(ctx, item.q, item.arg)
			if err != nil {
				return total, fmt.Errorf("storage: purge orphan device data: %w", err)
			}
			total += tag.RowsAffected()
		}
	}
	return total, nil
}

// AutoRenameDevice 将设备名称模板中的内置宏 {$SYS_NAME} 展开为采集到的 sysName。
// 仅当名称仍为模板（含 {$SYS_NAME}）时生效——展开固化后不再改动，手动命名不受影响；
// 展开结果与既有设备撞名时依次避让为 base(host)、base(host)2…；
// sysName 为空或设备不存在时静默跳过。幂等，可随每批样本安全调用。
func (s *Store) AutoRenameDevice(ctx context.Context, id int64, sysName string) error {
	sysName = strings.TrimSpace(sysName)
	if sysName == "" {
		return nil
	}
	var curName, host string
	err := s.pool.QueryRow(ctx, `SELECT name, host FROM devices WHERE id=$1`, id).Scan(&curName, &host)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // 设备已删除
	}
	if err != nil {
		return fmt.Errorf("storage: auto rename load device: %w", err)
	}
	if !strings.Contains(curName, macroSysName) {
		return nil // 非模板名（已展开固化或手动命名），不覆盖
	}
	base := strings.ReplaceAll(curName, macroSysName, sysName)
	if base == curName {
		return nil // sysName 字面等于宏等极端情况，防御性跳过
	}
	// 唯一名避让：base → base(host) → base(host)2 → …
	candidate := base
	for attempt := 0; ; attempt++ {
		if attempt == 1 {
			candidate = base + " (" + host + ")"
		} else if attempt > 1 {
			candidate = fmt.Sprintf("%s (%s)%d", base, host, attempt)
		}
		var n int
		if err := s.pool.QueryRow(ctx,
			`SELECT count(*) FROM devices WHERE name=$1 AND id<>$2`, candidate, id).Scan(&n); err != nil {
			return fmt.Errorf("storage: auto rename check name: %w", err)
		}
		if n == 0 {
			break
		}
	}
	// 乐观更新：名称仍为模板时才写（并发批次下只生效一次）
	tag, err := s.pool.Exec(ctx,
		`UPDATE devices SET name=$2, updated_at=now() WHERE id=$1 AND name=$3`, id, candidate, curName)
	if err != nil {
		return fmt.Errorf("storage: auto rename device: %w", err)
	}
	if tag.RowsAffected() > 0 {
		slog.Info("storage: device auto-named", "id", id, "from", curName, "to", candidate)
	}
	return nil
}

// GetDefaultCardLayout 返回设备的默认卡片布局快照（「存为默认」写入）。
// 未设置时返回 ErrNotFound，前端回退系统出厂默认。
func (s *Store) GetDefaultCardLayout(ctx context.Context, id int64) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT default_card_layout FROM devices WHERE id=$1`, id).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("storage: get default card layout: %w", err)
	}
	if len(raw) == 0 {
		return nil, ErrNotFound
	}
	return raw, nil
}

// SaveDefaultCardLayout 把传入布局快照为设备的默认卡片布局（重置时的恢复点）。
func (s *Store) SaveDefaultCardLayout(ctx context.Context, id int64, layout []byte) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE devices SET default_card_layout=$2, updated_at=now() WHERE id=$1`, id, layout)
	if err != nil {
		return fmt.Errorf("storage: save default card layout: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// SetDeviceRuntime 更新设备运行状态（采集轮回报）。
// 状态发生变化时写入 device_status_history，供可用性 SLA 统计使用。
func (s *Store) SetDeviceRuntime(ctx context.Context, id int64, status domain.DeviceStatus, lastSeen *time.Time, lastErr string) error {
	var oldStatus domain.DeviceStatus
	err := s.pool.QueryRow(ctx, `
	WITH old AS (SELECT status FROM devices WHERE id=$1)
	UPDATE devices SET status=$2, last_seen=COALESCE($3, last_seen), last_error=$4, updated_at=now()
	WHERE id=$1
	RETURNING (SELECT status FROM old)
	`, id, status, lastSeen, lastErr).Scan(&oldStatus)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		return fmt.Errorf("storage: set device runtime: %w", err)
	}
	if oldStatus != status {
		if _, err := s.pool.Exec(ctx, `
		INSERT INTO device_status_history (device_id, status, at) VALUES ($1, $2, now())
		`, id, status); err != nil {
			return fmt.Errorf("storage: insert device status history: %w", err)
		}
	}
	return nil
}

// GetCardLayout 返回设备卡片布局（JSONB 数组）。无布局记录时返回空切片。
func (s *Store) GetCardLayout(ctx context.Context, id int64) ([]byte, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT card_layout FROM devices WHERE id=$1`, id).Scan(&raw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("storage: get card layout: %w", err)
	}
	return raw, nil
}

// SaveCardLayout 保存设备卡片布局（JSONB 数组，前端拖拽编辑后回传）。
func (s *Store) SaveCardLayout(ctx context.Context, id int64, layout []byte) error {
	tag, err := s.pool.Exec(ctx,
		`UPDATE devices SET card_layout=$2, updated_at=now() WHERE id=$1`, id, layout)
	if err != nil {
		return fmt.Errorf("storage: save card layout: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// normalizeAuth 校正 SNMP 认证默认值。
func normalizeAuth(auth domain.SNMPAuth) domain.SNMPAuth {
	if auth.Version == "" {
		auth.Version = domain.SNMPVersion2c
	}
	return auth
}
