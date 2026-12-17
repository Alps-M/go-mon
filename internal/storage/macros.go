package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"go-mon/internal/domain"
)

// GlobalMacro 是一个全局宏（Zabbix 风格 {$NAME}）。
// Builtin 为内置预置项：不可删除（重新部署自动恢复），可编辑值。
type GlobalMacro struct {
	Name        string    `json:"name"`
	Value       string    `json:"value"`
	Description string    `json:"description"`
	Builtin     bool      `json:"builtin"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// GlobalRegexSub 是命名正则的一个子表达式（存储行）。
type GlobalRegexSub struct {
	Position      int    `json:"position"`
	Type          string `json:"type"`
	Expression    string `json:"expression"`
	CaseSensitive bool   `json:"case_sensitive"`
	Delimiter     string `json:"delimiter"`
}

// GlobalRegex 是一个 Zabbix 风格的命名正则（API 视图）：名称 + 有序子表达式列表。
// Builtin 为内置预置项：不可删除（重新部署自动恢复），可编辑子表达式。
type GlobalRegex struct {
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Builtin     bool             `json:"builtin"`
	Subs        []GlobalRegexSub `json:"expressions"`
	UpdatedAt   time.Time        `json:"updated_at"`
}

// GlobalTransform 是一个全局预处理模板（发现列文本变换，按名引用）。
// 内置模板（mac 等）不存库、免定义；本表存用户自定义项。
type GlobalTransform struct {
	Name        string            `json:"name"`
	Kind        string            `json:"kind"`
	Description string            `json:"description"`
	Params      map[string]string `json:"params,omitempty"`
	UpdatedAt   time.Time         `json:"updated_at"`
}

// ListGlobalTransforms 返回全部全局预处理模板（按名称排序）。
func (s *Store) ListGlobalTransforms(ctx context.Context) ([]GlobalTransform, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, kind, description, params, updated_at FROM global_transforms ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list global transforms: %w", err)
	}
	defer rows.Close()
	var out []GlobalTransform
	for rows.Next() {
		var t GlobalTransform
		var params []byte
		if err := rows.Scan(&t.Name, &t.Kind, &t.Description, &params, &t.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan global transform: %w", err)
		}
		if len(params) > 0 {
			if err := json.Unmarshal(params, &t.Params); err != nil {
				return nil, fmt.Errorf("storage: decode global transform params: %w", err)
			}
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// UpsertGlobalTransform 创建或更新全局预处理模板。
func (s *Store) UpsertGlobalTransform(ctx context.Context, name, kind, description string, params map[string]string) error {
	if params == nil {
		params = map[string]string{}
	}
	pb, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("storage: encode global transform params: %w", err)
	}
	_, err = s.pool.Exec(ctx, `
		INSERT INTO global_transforms (name, kind, description, params, updated_at) VALUES ($1, $2, $3, $4, now())
		ON CONFLICT (name) DO UPDATE SET kind = EXCLUDED.kind, description = EXCLUDED.description, params = EXCLUDED.params, updated_at = now()
	`, name, kind, description, pb)
	if err != nil {
		return fmt.Errorf("storage: upsert global transform: %w", err)
	}
	return nil
}

// DeleteGlobalTransform 删除全局预处理模板。
func (s *Store) DeleteGlobalTransform(ctx context.Context, name string) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM global_transforms WHERE name = $1`, name)
	if err != nil {
		return fmt.Errorf("storage: delete global transform: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GlobalTransformsList 返回全局预处理模板的编译视图（TransformDef 列表）。
func (s *Store) GlobalTransformsList(ctx context.Context) ([]domain.TransformDef, error) {
	list, err := s.ListGlobalTransforms(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]domain.TransformDef, 0, len(list))
	for _, t := range list {
		out = append(out, domain.TransformDef{Name: t.Name, Kind: t.Kind, Params: t.Params})
	}
	return out, nil
}

// ListGlobalMacros 返回全部全局宏（按名称排序）。
func (s *Store) ListGlobalMacros(ctx context.Context) ([]GlobalMacro, error) {
	rows, err := s.pool.Query(ctx, `SELECT name, value, description, builtin, updated_at FROM global_macros ORDER BY name`)
	if err != nil {
		return nil, fmt.Errorf("storage: list global macros: %w", err)
	}
	defer rows.Close()
	var out []GlobalMacro
	for rows.Next() {
		var m GlobalMacro
		if err := rows.Scan(&m.Name, &m.Value, &m.Description, &m.Builtin, &m.UpdatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan global macro: %w", err)
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// UpsertGlobalMacro 创建或更新全局宏。
func (s *Store) UpsertGlobalMacro(ctx context.Context, name, value, description string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO global_macros (name, value, description, updated_at) VALUES ($1, $2, $3, now())
		ON CONFLICT (name) DO UPDATE SET value = EXCLUDED.value, description = EXCLUDED.description, updated_at = now()
	`, name, value, description)
	if err != nil {
		return fmt.Errorf("storage: upsert global macro: %w", err)
	}
	return nil
}

// GlobalMacrosMap 返回全局宏的 name→value 映射（编译计划用）。
func (s *Store) GlobalMacrosMap(ctx context.Context) (map[string]string, error) {
	list, err := s.ListGlobalMacros(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(list))
	for _, m := range list {
		out[m.Name] = m.Value
	}
	return out, nil
}

// ListGlobalRegexes 返回全部全局正则（按名称分组，子表达式按 position 排序）。
func (s *Store) ListGlobalRegexes(ctx context.Context) ([]GlobalRegex, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT name, position, expr_type, expression, case_sensitive, delimiter, description, builtin, updated_at
		FROM global_regexes ORDER BY name, position
	`)
	if err != nil {
		return nil, fmt.Errorf("storage: list global regexes: %w", err)
	}
	defer rows.Close()

	byName := map[string]*GlobalRegex{}
	var order []string
	for rows.Next() {
		var (
			sub       GlobalRegexSub
			name      string
			r         GlobalRegex
			udpatedAt time.Time
		)
		if err := rows.Scan(&name, &sub.Position, &sub.Type, &sub.Expression, &sub.CaseSensitive, &sub.Delimiter, &r.Description, &r.Builtin, &udpatedAt); err != nil {
			return nil, fmt.Errorf("storage: scan global regex: %w", err)
		}
		g, ok := byName[name]
		if !ok {
			g = &GlobalRegex{Name: name, Description: r.Description, Builtin: r.Builtin, UpdatedAt: udpatedAt, Subs: []GlobalRegexSub{}}
			byName[name] = g
			order = append(order, name)
		}
		if udpatedAt.After(g.UpdatedAt) {
			g.UpdatedAt = udpatedAt
		}
		g.Subs = append(g.Subs, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]GlobalRegex, 0, len(order))
	for _, name := range order {
		out = append(out, *byName[name])
	}
	return out, nil
}

// UpsertGlobalRegex 创建/更新命名正则（整组替换：先删后插，保证子表达式列表一致）。
func (s *Store) UpsertGlobalRegex(ctx context.Context, name, description string, subs []domain.RegexSubExpr) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("storage: upsert global regex: %w", err)
	}
	defer tx.Rollback(ctx)
	// 保留原 builtin 标记（内置项可编辑子表达式但保持内置身份）
	var builtin bool
	if err := tx.QueryRow(ctx, `SELECT COALESCE(bool_or(builtin), false) FROM global_regexes WHERE name = $1`, name).Scan(&builtin); err != nil && err.Error() != "no rows in result set" {
		return fmt.Errorf("storage: upsert global regex: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM global_regexes WHERE name = $1`, name); err != nil {
		return fmt.Errorf("storage: upsert global regex: %w", err)
	}
	for i, sub := range subs {
		if _, err := tx.Exec(ctx, `
			INSERT INTO global_regexes (name, position, expr_type, expression, case_sensitive, delimiter, description, builtin)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		`, name, i, sub.Type, sub.Expression, sub.CaseSensitive, sub.Delimiter, description, builtin); err != nil {
			return fmt.Errorf("storage: upsert global regex: %w", err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("storage: upsert global regex: %w", err)
	}
	return nil
}

// DeleteGlobalRegex 删除全局正则；内置项拒绝删除；不存在返回 ErrNotFound。
func (s *Store) DeleteGlobalRegex(ctx context.Context, name string) error {
	var builtin bool
	err := s.pool.QueryRow(ctx, `SELECT builtin FROM global_regexes WHERE name = $1`, name).Scan(&builtin)
	if err != nil {
		return ErrNotFound
	}
	if builtin {
		return errors.New("storage: builtin regex cannot be deleted (edit its expressions instead)")
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM global_regexes WHERE name = $1`, name)
	if err != nil {
		return fmt.Errorf("storage: delete global regex: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteGlobalMacro 删除全局宏；内置项拒绝删除；不存在返回 ErrNotFound。
func (s *Store) DeleteGlobalMacro(ctx context.Context, name string) error {
	var builtin bool
	err := s.pool.QueryRow(ctx, `SELECT builtin FROM global_macros WHERE name = $1`, name).Scan(&builtin)
	if err != nil {
		return ErrNotFound
	}
	if builtin {
		return errors.New("storage: builtin macro cannot be deleted")
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM global_macros WHERE name = $1`, name)
	if err != nil {
		return fmt.Errorf("storage: delete global macro: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// GlobalRegexesMap 返回全局正则的 name→定义映射（编译计划用）。
func (s *Store) GlobalRegexesMap(ctx context.Context) (map[string]domain.GlobalRegexDef, error) {
	list, err := s.ListGlobalRegexes(ctx)
	if err != nil {
		return nil, err
	}
	out := make(map[string]domain.GlobalRegexDef, len(list))
	for _, r := range list {
		subs := make([]domain.RegexSubExpr, 0, len(r.Subs))
		for _, sub := range r.Subs {
			subs = append(subs, domain.RegexSubExpr{
				Position: sub.Position, Type: sub.Type, Expression: sub.Expression,
				CaseSensitive: sub.CaseSensitive, Delimiter: sub.Delimiter,
			})
		}
		out[r.Name] = domain.GlobalRegexDef{Subs: subs}
	}
	return out, nil
}

// builtinMacros 是预置的常用全局宏（SNMP 场景通用，用户可编辑/删除）。
var builtinMacros = []GlobalMacro{
	// MIB 根与网络设备通用 MIB 表基 OID（模板 OID 引用，如 {$IF_TABLE}.1.1.2）
	{Name: "SNMP_MIB2", Value: ".1.3.6.1.2.1", Description: "MIB-2 根 OID（system/interfaces 等标准组前缀）"},
	{Name: "IF_TABLE", Value: ".1.3.6.1.2.1.2.2", Description: "IF-MIB ifTable 基 OID（MIB-2 接口表）"},
	{Name: "IF_XTABLE", Value: ".1.3.6.1.2.1.31.1.1.1", Description: "IF-MIB ifXTable 列基 OID（64 位计数器族）"},
	{Name: "ENTITY_MIB", Value: ".1.3.6.1.2.1.47", Description: "ENTITY-MIB 基 OID（实体/槽位/传感器）"},
	// 厂商企业 OID（IANA Private Enterprise Numbers，设备固件烧死不可改）：
	// sysObjectID 自动挂载前缀引用（模板 sysobjectid_match 如 ['{$H3C_ENTERPRISE_OID}']）
	{Name: "HUAWEI_ENTERPRISE_OID", Value: ".1.3.6.1.4.1.2011", Description: "华为企业 OID（sysObjectID 自动挂载/私有 MIB 前缀）"},
	{Name: "H3C_ENTERPRISE_OID", Value: ".1.3.6.1.4.1.25506", Description: "新华三 H3C 企业 OID（sysObjectID 自动挂载/私有 MIB 前缀）"},
	{Name: "RUIJIE_ENTERPRISE_OID", Value: ".1.3.6.1.4.1.4881", Description: "锐捷企业 OID（sysObjectID 自动挂载/私有 MIB 前缀）"},
	{Name: "SNMP_TIMEOUT", Value: "3", Description: "SNMP 请求超时（秒），供表达式或脚本引用"},
	{Name: "SNMP_PORT", Value: "161", Description: "SNMP 默认端口"},
	// 触发器阈值宏（模板触发器表达式引用，如 > {$CPU_UTIL_CRIT}；
	// 对齐 Zabbix 模板宏 {$X.WARN}/{$X.CRIT} 阈值外置语义，改宏值即改全部触发器阈值）
	{Name: "CPU_UTIL_WARN", Value: "80", Description: "CPU 使用率告警阈值（%），模板触发器引用"},
	{Name: "CPU_UTIL_CRIT", Value: "95", Description: "CPU 使用率严重告警阈值（%），模板触发器引用"},
	{Name: "MEM_UTIL_WARN", Value: "80", Description: "内存使用率告警阈值（%），模板触发器引用"},
	{Name: "MEM_UTIL_CRIT", Value: "95", Description: "内存使用率严重告警阈值（%），模板触发器引用"},
	{Name: "IF_UTIL_WARN", Value: "80", Description: "接口带宽利用率告警阈值（%），模板触发器引用"},
	{Name: "IF_UTIL_CRIT", Value: "90", Description: "接口带宽利用率严重告警阈值（%），模板触发器引用"},
	{Name: "DISK_UTIL_WARN", Value: "85", Description: "磁盘（存储）使用率告警阈值（%），模板触发器引用"},
	{Name: "DISK_UTIL_CRIT", Value: "95", Description: "磁盘（存储）使用率严重告警阈值（%），模板触发器引用"},
	{Name: "TEMP_WARN", Value: "55", Description: "设备温度告警阈值（℃），模板触发器引用"},
	{Name: "TEMP_CRIT", Value: "70", Description: "设备温度严重告警阈值（℃），模板触发器引用"},
	// mini_snmpd（UCD-SNMP）主机资源模板阈值宏（LOAD_WARN/CPU_BUSY_CRIT/MEM_AVAIL_PCT_WARN）
	// 随 ruijie-owrt-system 模板退役一并移除预置；存量部署中已入库的行保留可用，
	// 用户可在「全局宏与正则」页自行增删。
}

// builtinRegexes 是预置的常用命名正则（LLD 过滤引用 @name）。
// 每个为一个子表达式（type=true 正则命中）；展示 Zabbix 多子表达式组合的示例见
// nonphysicalif（字符串未包含的组合）。
var builtinRegexes = []GlobalRegex{
	{Name: "nullif", Description: "空口与环回口（华为 NULL0/InLoopBack、Linux lo）", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeTrue, Expression: `(?i)^(null|lo)[0-9]*$`},
	}},
	{Name: "physicalif", Description: "常见物理接口名前缀（华为/华三/思科/Juniper）", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeTrue, Expression: `(?i)^(gigabit|ten-gig|ten-gigabit|40ge|100ge|xge|ethernet|fastethernet|xe-\d|ge-\d|et-\d)`},
	}},
	{Name: "vlanif", Description: "VLAN 虚接口", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeTrue, Expression: `(?i)^vlan-?if\d+$`},
	}},
	{Name: "mgmtif", Description: "管理口（华为 METH/华三 M-GE/思科 mgmt）", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeTrue, Expression: `(?i)^(meth|mgmt|me[0-9]|ma[0-9]|management|mgmt_if)`},
	}},
	{Name: "tunnelif", Description: "隧道接口", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeTrue, Expression: `(?i)^(tunnel|tun)\d*$`},
	}},
	{Name: "dialerif", Description: "拨号/PPPoE 接口", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeTrue, Expression: `(?i)^(dialer|pppoe)\d*$`},
	}},
	// 多子表达式组合示例（Zabbix Combined result：子表达式 AND）
	{Name: "nonphysicalif", Description: "非物理口（子表达式 AND 组合示例：任一未包含即不命中）", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeNotIncluded, Expression: "Gigabit"},
		{Position: 1, Type: domain.RegexTypeNotIncluded, Expression: "Ten-Gig"},
	}},
	// 对齐 Zabbix 官方默认 "Network interfaces for discovery"（结果为假的组合）
	{Name: "network-interfaces-discovery", Description: "网络接口发现（对齐 Zabbix 默认：排除环回/空口/管理口等虚拟口）", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeFalse, Expression: `^(lo|LoopBack|InLoopBack|null|NULL)[0-9.]*$`},
		{Position: 1, Type: domain.RegexTypeFalse, Expression: `^(vlanif|Vlanif|Vlan-interface)[0-9]+$`},
		{Position: 2, Type: domain.RegexTypeFalse, Expression: `^(meth|Meth|mgmt|M-GigabitEthernet)[0-9.]*$`},
		{Position: 3, Type: domain.RegexTypeFalse, Expression: `^(tunnel|Tunnel|dialer|Dialer|Wlan-Bss|Register-Tunnel)[0-9]*$`},
	}},
	// 华为接口模板配套的发现过滤（实网环境固化为内置：前 4 条同上，
	// 追加 Vlanif 宽松匹配与 WLAN 射频口排除）
	{Name: "interface", Description: "网络接口发现（对齐 Zabbix 默认：排除环回/空口/管理口等虚拟口）", Subs: []GlobalRegexSub{
		{Position: 0, Type: domain.RegexTypeFalse, Expression: `^(lo|LoopBack|InLoopBack|null|NULL)[0-9.]*$`},
		{Position: 1, Type: domain.RegexTypeFalse, Expression: `^(vlanif|Vlanif|Vlan-interface)[0-9]+$`},
		{Position: 2, Type: domain.RegexTypeFalse, Expression: `^(meth|Meth|mgmt|M-GigabitEthernet)[0-9.]*$`},
		{Position: 3, Type: domain.RegexTypeFalse, Expression: `^(tunnel|Tunnel|dialer|Dialer|Wlan-Bss|Register-Tunnel)[0-9]*$`},
		{Position: 4, Type: domain.RegexTypeFalse, Expression: `^(vlanif|Vlanif|Vlan-interface)`},
		{Position: 5, Type: domain.RegexTypeFalse, Expression: `^(Wlan-Radio)`},
	}},
}

// SeedBuiltinGlobalVars 写入内置宏与正则（仅不存在时创建，不覆盖用户修改）。
// hub 启动时调用一次；幂等。
func (s *Store) SeedBuiltinGlobalVars(ctx context.Context) error {
	for _, m := range builtinMacros {
		// 同名冲突确保内置身份（存量用户自建同名项转为内置，值不覆盖）
		tag, err := s.pool.Exec(ctx, `
			INSERT INTO global_macros (name, value, description, builtin) VALUES ($1, $2, $3, true)
			ON CONFLICT (name) DO UPDATE SET builtin = true
		`, m.Name, m.Value, m.Description)
		if err != nil {
			return fmt.Errorf("storage: seed global macro %s: %w", m.Name, err)
		}
		_ = tag
	}
	for _, r := range builtinRegexes {
		var n int
		if err := s.pool.QueryRow(ctx, `SELECT count(*) FROM global_regexes WHERE name = $1`, r.Name).Scan(&n); err != nil {
			return fmt.Errorf("storage: seed global regex %s: %w", r.Name, err)
		}
		if n > 0 {
			// 已存在（可能被用户修改），不覆盖内容；同名非内置项转为内置身份
			if _, err := s.pool.Exec(ctx, `UPDATE global_regexes SET builtin = true WHERE name = $1 AND NOT builtin`, r.Name); err != nil {
				return fmt.Errorf("storage: mark builtin regex %s: %w", r.Name, err)
			}
			continue
		}
		for _, sub := range r.Subs {
			if _, err := s.pool.Exec(ctx, `
				INSERT INTO global_regexes (name, position, expr_type, expression, case_sensitive, delimiter, description, builtin)
				VALUES ($1, $2, $3, $4, $5, $6, $7, true)
			`, r.Name, sub.Position, sub.Type, sub.Expression, sub.CaseSensitive, sub.Delimiter, r.Description); err != nil {
				return fmt.Errorf("storage: seed global regex %s: %w", r.Name, err)
			}
		}
	}
	return nil
}

