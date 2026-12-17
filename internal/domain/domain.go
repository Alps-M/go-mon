// Package domain 定义跨模块共享的核心领域模型：
// 设备与 SNMP 认证、模板编译产物（采集计划）、监控实例与样本。
// 各包（collector、agent、tsdb、server）只依赖本包定义的模型进行协作。
package domain

import (
	"fmt"
	"regexp"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// 设备
// ---------------------------------------------------------------------------

// DeviceStatus 表示设备采集可用性状态机的状态。
type DeviceStatus string

const (
	// DeviceUnknown 表示尚未完成首次采集探测。
	DeviceUnknown DeviceStatus = "unknown"
	// DeviceAvailable 表示最近一轮采集成功。
	DeviceAvailable DeviceStatus = "available"

	// DeviceKindSNMP / DeviceKindHost 是设备种类常量（Beszel 式主机自监控）。
	DeviceKindSNMP = "snmp"
	DeviceKindHost = "host"
	// DeviceUnreachable 表示连续多次采集失败（次数见 collector 配置）。
	DeviceUnreachable DeviceStatus = "unreachable"
)

// SNMPAuth 是设备的 SNMP 认证配置，以 JSONB 存储于 devices.snmp_auth。
// v2c 使用 community；v3 使用 V3 结构（密码字段在存储层整体加密）。
type SNMPAuth struct {
	Version   string     `json:"version"`
	Community string     `json:"community,omitempty"`
	V3        SNMPV3Auth `json:"v3,omitempty"`
}

// SNMPV3Auth 是 SNMPv3 USM 参数。
type SNMPV3Auth struct {
	UserName      string `json:"user,omitempty"`
	SecurityLevel string `json:"security_level,omitempty"` // noAuthNoPriv | authNoPriv | authPriv
	AuthProto     string `json:"auth_proto,omitempty"`     // SHA | SHA256 | SHA512 | MD5
	AuthPass      string `json:"auth_pass,omitempty"`      // 存储层加密（enc:v1: 前缀）
	PrivProto     string `json:"priv_proto,omitempty"`     // AES | AES192 | AES256 | DES
	PrivPass      string `json:"priv_pass,omitempty"`      // 存储层加密（enc:v1: 前缀）
	ContextName   string `json:"context_name,omitempty"`
}

const (
	// SNMPVersion2c 是社区字符串版本。
	SNMPVersion2c = "2c"
	// SNMPVersion3 是 USM 版本（M2.3 起支持）。
	SNMPVersion3 = "3"
)

// V3 安全级别常量。
const (
	V3SecurityNoAuthNoPriv = "noAuthNoPriv"
	V3SecurityAuthNoPriv   = "authNoPriv"
	V3SecurityAuthPriv     = "authPriv"
)

// Device 是一台被监控的 SNMP 设备。
// AgentID 为空表示由 hub 内置采集器负责；否则由对应远程 agent 采集。
// CardTemplateID 为空时卡片内容由挂载的采集模板 cards 定义生成。
// HostSysInfo 是 agent 上报的所在机器静态系统信息（Beszel 式主机面板数据源）。
// 由 hello 消息携带（主机自监控开启时），存入 devices.sys_info，界面信息面板展示。
type HostSysInfo struct {
	Hostname        string `json:"hostname,omitempty"`         // 主机名（与 devices.host 对齐）
	Platform        string `json:"platform,omitempty"`         // 发行版（ubuntu/debian/darwin/windows）
	PlatformVersion string `json:"platform_version,omitempty"` // 发行版版本号
	OS              string `json:"os,omitempty"`               // 内核家族（linux/darwin/windows）
	KernelVersion   string `json:"kernel_version,omitempty"`   // 内核版本
	KernelArch      string `json:"kernel_arch,omitempty"`      // 内核架构（x86_64/arm64）
	GoArch          string `json:"go_arch,omitempty"`          // agent 编译目标架构（amd64/arm64）
	AgentVersion    string `json:"agent_version,omitempty"`    // agent 二进制版本
}

type Device struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	// Kind 是设备种类：snmp = SNMP 采集目标（默认）；host = agent 主机自监控
	// 设备（Beszel 式：agent 所在机器的系统指标，无 SNMP 采集）。
	Kind string `json:"kind,omitempty"`
	// NameTemplate 是名称的原始模板（可含内置宏 {$SYS_NAME}），编辑表单据此还原；
	// Name 是展开后的显示值（宏不可用时回退 host）。
	NameTemplate    string   `json:"name_template,omitempty"`
	Host            string   `json:"host"`
	Port            int      `json:"port"`
	AgentID         *int64   `json:"agent_id"`
	GroupID         *int64   `json:"group_id"`
	GroupName       string   `json:"group_name,omitempty"`
	AgentName       string   `json:"agent_name,omitempty"` // 采集方 agent 名称（连表展示，空=无归属）
	CardTemplateID  *int64   `json:"card_template_id"`
	TemplateIDs     []int64  `json:"template_ids"`
	Auth            SNMPAuth `json:"-"`
	AuthVersion     string   `json:"auth_version"` // 回传版本供前端表单切换
	V3User          string   `json:"v3_user,omitempty"`
	V3SecurityLevel string   `json:"v3_security_level,omitempty"`
	V3AuthProto     string   `json:"v3_auth_proto,omitempty"`
	V3PrivProto     string   `json:"v3_priv_proto,omitempty"`
	V3ContextName   string   `json:"v3_context_name,omitempty"`
	AuthSet         bool     `json:"auth_set"` // 凭据是否已设置
	// 凭据明文回显（登录会话内可见，编辑表单直接展示当前值；留空提交仍表示保持不变）
	AuthCommunity string            `json:"auth_community,omitempty"`
	V3AuthPass    string            `json:"v3_auth_pass,omitempty"`
	V3PrivPass    string            `json:"v3_priv_pass,omitempty"`
	Macros        map[string]string `json:"macros,omitempty"` // 设备级宏（覆盖全局/模板同名宏）
	Status        DeviceStatus      `json:"status"`
	LastSeen      *time.Time        `json:"last_seen"`
	LastError     string            `json:"last_error"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
	// CardAutoSize 控制详情页卡片按内容自适应高度（表格卡行数驱动）；
	// 仅在用户未手动保存过布局时生效，手动布局保存后以手动为准。
	// host 设备默认开启，SNMP 设备默认关闭（编辑表单逐台开关）。
	CardAutoSize bool `json:"card_auto_size"`
	// LLDPEnabled 控制本设备是否参与 LLDP 邻居轮询（与全局开关两级联动，
	// 生效 = 全局开 && 设备开）。host 设备无 SNMP 采集，编译计划时天然跳过。
	LLDPEnabled bool `json:"lldp_enabled"`
	// SysInfo 是 agent 上报的静态主机系统信息（host 设备的系统面板数据源，
	// hello/sysinfo 路径刷新）；SNMP 设备为空。
	SysInfo *HostSysInfo `json:"sys_info,omitempty"`
}

// GlobalVars 是编译采集计划时的全局静态变量集合：
// Macros 为全局宏（{$NAME} → value），Regexes 为全局命名正则（@name → 定义），
// Transforms 为全局预处理模板（发现列 transforms 按名引用；模板级同名定义优先）。
type GlobalVars struct {
	Macros     map[string]string
	Regexes    map[string]GlobalRegexDef
	Transforms []TransformDef
}

// GlobalRegexDef 是一个 Zabbix 风格的命名正则：有序子表达式列表，
// 组合结果为所有子表达式求值的 AND。
type GlobalRegexDef struct {
	Subs []RegexSubExpr
}

// 全局正则子表达式类型（对齐 Zabbix 表达式类型）。
const (
	RegexTypeIncluded    = "included"     // 字符串已包含
	RegexTypeAnyIncluded = "any_included" // 任何字符串已包含（按分隔符拆分任一命中）
	RegexTypeNotIncluded = "not_included" // 字符串未包含
	RegexTypeTrue        = "true"         // 结果为真（正则命中）
	RegexTypeFalse       = "false"        // 结果为假（正则未命中）
)

// RegexSubExpr 是命名正则的一个子表达式。
type RegexSubExpr struct {
	Position      int    `json:"position"`
	Type          string `json:"type"`
	Expression    string `json:"expression"`
	CaseSensitive bool   `json:"case_sensitive"`
	Delimiter     string `json:"delimiter,omitempty"` // any_included 类型的分隔符（逗号/点/斜杠）
}

// Eval 对测试值求值单个子表达式（对齐 Zabbix 语义，返回 TRUE/FALSE）。
func (s RegexSubExpr) Eval(value string) bool {
	switch s.Type {
	case RegexTypeIncluded:
		return containsFold(value, s.Expression, s.CaseSensitive)
	case RegexTypeAnyIncluded:
		delim := s.Delimiter
		if delim == "" {
			delim = ","
		}
		for _, part := range strings.Split(s.Expression, delim) {
			if part != "" && containsFold(value, part, s.CaseSensitive) {
				return true
			}
		}
		return false
	case RegexTypeNotIncluded:
		return !containsFold(value, s.Expression, s.CaseSensitive)
	case RegexTypeFalse:
		return !s.regexpMatch(value)
	default: // RegexTypeTrue
		return s.regexpMatch(value)
	}
}

// Eval 组合求值：全部子表达式为真时结果为真（Zabbix Combined result）。
func (d GlobalRegexDef) Eval(value string) bool {
	for _, sub := range d.Subs {
		if !sub.Eval(value) {
			return false
		}
	}
	return len(d.Subs) > 0
}

func containsFold(value, sub string, caseSensitive bool) bool {
	if value == "" && sub == "" {
		return true
	}
	if caseSensitive {
		return strings.Contains(value, sub)
	}
	return strings.Contains(strings.ToLower(value), strings.ToLower(sub))
}

func (s RegexSubExpr) regexpMatch(value string) bool {
	pattern := s.Expression
	if !s.CaseSensitive && !strings.Contains(pattern, "(?i)") {
		pattern = "(?i)" + pattern
	}
	re, err := regexp.Compile(pattern)
	if err != nil {
		return false // 非法正则按不命中处理（保存时已校验，防御旧数据）
	}
	return re.MatchString(value)
}

// DeviceGroup 是设备的逻辑分组（如按网络区域/楼层划分）。
type DeviceGroup struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// ---------------------------------------------------------------------------
// 模板与采集计划
// ---------------------------------------------------------------------------

// ValueType 声明指标的 SNMP 语义类型，决定取值解析与默认处理方式。
type ValueType string

const (
	// ValueGauge 为瞬时值，直接存储。
	ValueGauge ValueType = "gauge"
	// ValueCounter 为单调递增计数器，需要 rate/delta 处理。
	ValueCounter ValueType = "counter"
	// ValueEnum 为枚举值（如 ifOperStatus），数值存储并附带文本标签。
	ValueEnum ValueType = "enum"
	// ValueString 为文本值（如 sysName），只进实时通道，不进时序。
	ValueString ValueType = "string"
	// ValueTimeticks 为 TimeTicks（百分之一秒），自动换算为秒。
	ValueTimeticks ValueType = "timeticks"
)

// RateConfig 是 rate/delta 步骤的可选参数。
type RateConfig struct {
	// Max 为速率（delta 步骤时为每周期增量）的绝对上限：超过视为采集读数错乱，
	// 丢弃该点并重置基线（对齐 Zabbix preprocessing 的范围校验丢弃）。
	// 0 表示不启用显式上限（统计尖峰防御始终生效）。
	Max float64 `yaml:"max,omitempty" json:"max,omitempty"`
}

// ProcessingStep 是指标处理管道中的一个步骤（借鉴 Zabbix preprocessing）。
// 同一结构体中非 nil 的字段即生效的步骤类型。
type ProcessingStep struct {
	Rate     *RateConfig `yaml:"rate,omitempty" json:"rate,omitempty"`         // counter → 每秒速率（含回绕、断点与尖峰保护）
	Delta    *struct{}   `yaml:"delta,omitempty" json:"delta,omitempty"`       // counter → 每周期增量
	Multiply *float64    `yaml:"multiply,omitempty" json:"multiply,omitempty"` // 常数乘法
	Divide   *float64    `yaml:"divide,omitempty" json:"divide,omitempty"`     // 常数除法
	Expr     string      `yaml:"expr,omitempty" json:"expr,omitempty"`         // 表达式计算，可引用实例宏（小写形式）
	Mac      *struct{}   `yaml:"mac,omitempty" json:"mac,omitempty"`           // OctetString 原始字节 → XX:XX:XX:XX:XX:XX（发现列文本步骤）
}

// MetricDef 声明一个指标的 OID 与处理方式。
// OID 是列前缀：采集时对该前缀 BulkWalk，按 OID 后缀索引归组到实例。
// Interval 非空时覆盖 MetricGroup.Interval，实现 per-metric 采集频率（如流量 60s、错误指标 300s）。
type MetricDef struct {
	Symbol   string    `yaml:"symbol" json:"symbol"`                         // series 名称，如 ifHCInOctets
	OID      string    `yaml:"oid" json:"oid"`                               // 形如 .1.3.6.1.2.1.31.1.1.1.6
	Type     ValueType `yaml:"type" json:"type"`                             // 默认 gauge
	Interval string    `yaml:"interval,omitempty" json:"interval,omitempty"` // 可选：覆盖组间隔
	// HistoryDays 是原始数据保存天数（Zabbix item history 语义）。
	// 空值回退全局默认（GOMON_RETENTION_DETAIL_DAYS），并受 raw 硬上限封顶。
	HistoryDays *int              `yaml:"history_days,omitempty" json:"history_days,omitempty"`
	Processing  []ProcessingStep  `yaml:"processing,omitempty" json:"processing,omitempty"`
	EnumValues  map[string]string `yaml:"enum_values,omitempty" json:"enum_values,omitempty"`
	Scale       float64           `yaml:"scale,omitempty" json:"scale,omitempty"` // 原始值缩放（如 TimeTicks→秒），0 表示 1
}

// IndexDef 声明实例索引的标签名。M1 仅支持整数索引（ifIndex 等）。
type IndexDef struct {
	LabelName string `yaml:"labelname" json:"labelname"`
}

// TransformDef 是一个发现列预处理模板（对齐 Zabbix 预处理步骤 /
// snmp_exporter 类型转换语义）：发现列按名称引用，实例宏生成前对
// walk 原始值做文本变换。内置模板 name 与 kind 同名；自定义模板
// 定义于模板 YAML 顶层 transforms 列表，供本模板的发现列引用。
type TransformDef struct {
	Name   string            `yaml:"name" json:"name"`                         // 引用名（模板内唯一，可覆盖内置同名）
	Kind   string            `yaml:"kind" json:"kind"`                         // 转换种类：mac（后续可扩 regex/split 等）
	Params map[string]string `yaml:"params,omitempty" json:"params,omitempty"` // 参数表（按 kind 解释）
}

// BuiltinTransforms 是系统内置预处理模板（发现列引用时免定义）。
var BuiltinTransforms = []TransformDef{
	{Name: "mac", Kind: "mac"},           // OctetString 字节 → XX:XX:XX:XX:XX:XX（MAC 地址列）
	{Name: "mac_text", Kind: "mac_text"}, // 十六进制文本 → 小写冒号格式（72a6f1958b34 等）
}

// ValidateTransformDef 校验一个预处理模板定义：kind 必须是已实现的转换种类，
// 需要参数的 kind（replace/extract 的 pattern）在保存/下发阶段即校验，
// 避免运行期静默保留原值。错误信息面向配置者（含参数名与示例）。
func ValidateTransformDef(where string, t TransformDef) error {
	switch t.Kind {
	case "mac", "mac_text", "trim", "lower", "upper":
		// 无参数要求；多余参数忽略
	case "replace", "extract":
		if t.Params == nil || t.Params["pattern"] == "" {
			return fmt.Errorf("%s: kind %q requires a 'pattern' param (如 \"/name$\" 或 \"VLAN(\\d+)\")", where, t.Kind)
		}
		if _, err := regexp.Compile(t.Params["pattern"]); err != nil {
			return fmt.Errorf("%s: invalid 'pattern' param: %v", where, err)
		}
	default:
		return fmt.Errorf("%s: unknown transform kind %q (可选 mac/mac_text/trim/replace/extract/lower/upper)", where, t.Kind)
	}
	return nil
}

// DiscoveryDef 声明一个 LLD 发现 OID：walk 后每个索引实例获得一个宏值。
type DiscoveryDef struct {
	Macro string `yaml:"macro" json:"macro"` // 宏名，如 ifname；引用形式 {ifname}
	OID   string `yaml:"oid" json:"oid"`
	// Transforms 是预处理模板引用名列表（内置 mac 或模板级 transforms 定义），
	// 按序执行。旧 Processing 字段（强类型 mac 步骤）保留兼容，先于 Transforms 执行。
	Transforms []string `yaml:"transforms,omitempty" json:"transforms,omitempty"`
	// Processing 是发现列文本预处理步骤的旧式强类型写法（deprecated）。
	// 与指标的数值管道不同，这里仅支持文本转换（当前 mac 一种）：
	// OctetString 原始字节（MAC 地址等二进制列）格式化为易读文本后再进宏/标签。
	Processing []ProcessingStep `yaml:"processing,omitempty" json:"processing,omitempty"`
}

// LookupDef 声明一次索引翻译：把索引 OID 的取值变成可读标签（snmp_exporter 语义）。
type LookupDef struct {
	SourceIndexes []string `yaml:"source_indexes" json:"source_indexes"` // M1 仅支持单索引
	LookupOID     string   `yaml:"lookup" json:"lookup"`
	LabelName     string   `yaml:"labelname" json:"labelname"`
}

// FilterRule 是一条实例过滤规则：宏值匹配 regex。
// Match 非 nil 时（@name 引用全局命名正则，编译期展开）使用组合匹配器
// （Zabbix 语义：子表达式 AND），Regex 字段忽略。Match 不出现在 YAML 配置中。
type FilterRule struct {
	Macro string          `yaml:"macro" json:"macro"`
	Regex string          `yaml:"regex" json:"regex"`
	Match *GlobalRegexDef `yaml:"-" json:"match,omitempty"`
}

// FilterDef 过滤发现实例：include 全部命中才保留，exclude 任一命中即丢弃。
type FilterDef struct {
	Include []FilterRule `yaml:"include,omitempty" json:"include,omitempty"`
	Exclude []FilterRule `yaml:"exclude,omitempty" json:"exclude,omitempty"`
}

// MetricGroup 是一个采集调度单元：同组指标在一次采集轮中完成。
// 含 Discovery/Index/Lookup 的组是 LLD 组，按实例展开；否则为标量组。
type MetricGroup struct {
	Name      string         `yaml:"name" json:"name"`
	Interval  string         `yaml:"interval" json:"interval"` // 形如 60s、5m
	Discovery []DiscoveryDef `yaml:"discovery,omitempty" json:"discovery,omitempty"`
	Indexes   []IndexDef     `yaml:"indexes,omitempty" json:"indexes,omitempty"`
	Lookups   []LookupDef    `yaml:"lookups,omitempty" json:"lookups,omitempty"`
	Filter    *FilterDef     `yaml:"filter,omitempty" json:"filter,omitempty"`
	Metrics   []MetricDef    `yaml:"metrics" json:"metrics"`
}

// CollectionPlan 是模板展开编译后的采集计划（agent 的消费单元）。
// 宏已完成设备级替换；结构同时作为 M2 agent 配置下发的消息载荷。
type CollectionPlan struct {
	DeviceID int64 `json:"device_id"`
	// LLDPEnabled 随设备带出：agent 的 LLDP 轮询器据此跳过该设备
	// （内置/远程 agent 同源生效；全局开关在 hub 侧另行把门）。
	LLDPEnabled bool              `json:"lldp_enabled"`
	Name        string            `json:"name"`
	Host        string            `json:"host"`
	Port        int               `json:"port"`
	Auth        SNMPAuth          `json:"auth"`
	Groups      []MetricGroup     `json:"groups"`
	Cards       []CardDef         `json:"cards,omitempty"` // 继承链合并后的展示卡片
	Macros      map[string]string `json:"macros,omitempty"`
	// Transforms 是模板级自定义预处理模板定义（发现列 Transforms 引用解析用）；
	// 内置模板（BuiltinTransforms）不在此列，agent 侧同样内置。
	Transforms []TransformDef `json:"transforms,omitempty"`
}

// Template 是一个采集模板记录（YAML 文本的数据库承载）。
// 模板内容结构见 internal/template 包的 File。
type Template struct {
	ID      int64  `json:"id"`
	Name    string `json:"name"`
	Yaml    string `json:"yaml"`
	Builtin bool   `json:"builtin"`
	// UserModified 标记内置模板已被用户定制（编辑过即置位）：启动同步不再用
	// 发布物覆盖该模板，用户的修改在重启/升级后保留。自定义模板恒为 false。
	UserModified bool `json:"user_modified"`
	// Kind 是模板种类："" = SNMP 网络设备模板；"host" = 主机自监控模板。
	// 设备挂载时前后端按 kind 过滤，采集计划编译同样跳过不匹配的组合，
	// 保证网络设备/主机设备两条告警链路互不混挂。
	Kind      string    `json:"kind,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// TemplateTrigger 是模板内定义的触发器（对齐 Zabbix：触发器定义在模板上，
// 挂载该模板的设备自动应用）。YAML 段名 triggers。
// 表达式引用采集组/指标宏 {{GROUP.SYMBOL}}（该模板采集的实时值），
// 支持 {$GLOBAL_MACRO} 全局宏（阈值外置，如 > {$CPU_UTIL_WARN}）；
// 支持 Zabbix 历史函数 last/avg/min/max/sum/delta/count/nodata/change（内部 triggerexpr 包）。
// 保存模板时按 Key 同步进 alert_rules（template_id 关联）。
type TemplateTrigger struct {
	Key  string `yaml:"key,omitempty" json:"key"` // 稳定标识（同步幂等），空=由 name 生成
	Name string `yaml:"name" json:"name"`         // 触发器名（如 "CPU 使用率过高"）
	// Expr 为问题表达式（Zabbix Problem expression），评估为 TRUE 时进入问题状态。
	Expr string `yaml:"expr" json:"expr"`
	// OK 事件生成模式（Zabbix "OK event generation"），三选一：
	//   expression          条件不满足即恢复（默认）
	//   recovery_expression 问题表达式为 FALSE 且恢复表达式为 TRUE 才恢复（滞后区防抖动）
	//   none                永不自动恢复，仅手动关闭
	// 空 = 自动推导：配置了 recovery_expr → recovery_expression，否则 expression。
	RecoveryMode string `yaml:"recovery_mode,omitempty" json:"recovery_mode,omitempty"`
	// RecoveryExpr 恢复表达式，仅 recovery_expression 模式下有效。
	RecoveryExpr string `yaml:"recovery_expr,omitempty" json:"recovery_expr,omitempty"`
	// ManualClose 允许手动关闭（Zabbix "Allow manual close"）；none 模式强制视为允许。
	ManualClose bool   `yaml:"manual_close,omitempty" json:"manual_close,omitempty"`
	Severity    string `yaml:"severity,omitempty" json:"severity,omitempty"`         // info|warning|average|high|critical
	ForDuration int    `yaml:"for_duration,omitempty" json:"for_duration,omitempty"` // 持续秒数（条件持续 N 秒才触发）
	Enabled     *bool  `yaml:"enabled,omitempty" json:"enabled,omitempty"`           // 默认 true
	Description string `yaml:"description,omitempty" json:"description,omitempty"`
	// GraphWindow 触发器级图形时间窗（"5m"/"15m"/"1h"…，空=跟随动作配置/默认 1h）。
	// 告警附图覆盖自告警时刻往前该时长（对齐 Zabbix 触发器级定制、Grafana 通知附图），
	// 优先级高于动作步骤的 GraphWindow。
	GraphWindow string `yaml:"graph_window,omitempty" json:"graph_window,omitempty"`
	// DependsOn 依赖的上游触发器（name 或 key 列表，须为本模板内已有触发器）。
	// 对齐 Zabbix trigger dependency：上游存在 firing 事件时，本触发器命中
	// 不再发送通知（事件照常记录）。模板同步时解析为 alert_rule_deps。
	DependsOn []string `yaml:"depends_on,omitempty" json:"depends_on,omitempty"`
}

// 恢复模式常量（对齐 Zabbix OK event generation 三选一）。
const (
	RecoveryModeExpression         = "expression"          // 条件不满足即恢复
	RecoveryModeRecoveryExpression = "recovery_expression" // 问题 FALSE 且恢复表达式 TRUE 才恢复
	RecoveryModeNone               = "none"                // 永不自动恢复，仅手动关闭
)

// NormalizeRecoveryMode 把恢复模式归一化到合法三值之一：
// 空值按 recoveryExpr 推导；非法值回退 expression（带推导语义）。
func NormalizeRecoveryMode(mode string, recoveryExpr string) (string, error) {
	if strings.TrimSpace(mode) == "" {
		if strings.TrimSpace(recoveryExpr) != "" {
			return RecoveryModeRecoveryExpression, nil
		}
		return RecoveryModeExpression, nil
	}
	switch mode {
	case RecoveryModeExpression, RecoveryModeRecoveryExpression, RecoveryModeNone:
		return mode, nil
	}
	return "", fmt.Errorf("recovery_mode must be %s|%s|%s", RecoveryModeExpression, RecoveryModeRecoveryExpression, RecoveryModeNone)
}

// TriggerKey 归一化：Key 为空时由 Name 生成稳定标识（同步幂等）。
func (t *TemplateTrigger) TriggerKey() string {
	if k := strings.TrimSpace(t.Key); k != "" {
		return k
	}
	return strings.TrimSpace(t.Name)
}

// TemplateTriggerRule 是待同步进 alert_rules 的一条模板触发器。
// 由 template 包从 YAML triggers 段生成（表达式已完成校验），
// storage.SyncTemplateTriggers 消费（upsert 进告警规则）。
type TemplateTriggerRule struct {
	Key  string // 稳定标识（同步幂等依据）
	Name string
	Expr string
	// RecoveryMode/RecoveryExpr：Zabbix OK 事件生成语义（见 TemplateTrigger 注释）。
	RecoveryMode string
	RecoveryExpr string
	// ManualClose 允许手动关闭（Zabbix Allow manual close）。
	ManualClose bool
	ForDuration int
	Severity    string
	Enabled     bool
	// DerivedGroup/DerivedSymbol 由表达式首个 {{GROUP.SYMBOL}} 占位推导，
	// 告警引擎以此圈定评估范围。
	DerivedGroup  string
	DerivedSymbol string
	// GraphWindow 触发器级图形时间窗（模板同步进 alert_rules）。
	GraphWindow string
	// DependsOn 依赖的上游触发器 Key 列表（已按 name/key 归一化为 Key），
	// 模板同步时解析为 alert_rule_deps（下游 rule_id → 上游 rule_id）。
	DependsOn []string
}

// 严重级别数值（对齐 Zabbix severity 0-5，宏 EVENT.NSEVERITY 用）。
func SeverityRank(s string) int {
	switch s {
	case AlertSeverityInfo:
		return 1
	case AlertSeverityWarning:
		return 2
	case AlertSeverityAverage:
		return 3
	case AlertSeverityHigh:
		return 4
	case AlertSeverityCritical:
		return 5
	}
	return 0
}

// IsValidSeverity 校验严重级别是否为合法枚举。
func IsValidSeverity(s string) bool {
	switch s {
	case AlertSeverityInfo, AlertSeverityWarning, AlertSeverityAverage, AlertSeverityHigh, AlertSeverityCritical:
		return true
	}
	return false
}

// DiscoveryEvent 是一次自动发现事件（对齐 Zabbix discovery event）：
// 发现任务完成（发现新设备）或 agent 自注册成功时产生，供发现类动作评估。
type DiscoveryEvent struct {
	Kind    string   `json:"kind"`    // devices（任务发现设备）| agent（agent 自注册）
	Target  string   `json:"target"`  // 发现目标（网段）；agent 事件为空
	Agent   string   `json:"agent"`   // 执行发现的 agent 名（0=hub 内置显示 "hub 内置"）
	Devices []string `json:"devices"` // 发现的设备概览行（"sysName (IP)"）
}

// DevicesJoined 返回设备概览的多行文本（通知正文的发现设备列表用）。
func (ev DiscoveryEvent) DevicesJoined() string {
	return strings.Join(ev.Devices, ", ")
}

// ---------------------------------------------------------------------------
// 实例与样本
// ---------------------------------------------------------------------------

// Instance 是 LLD 发现并物化的一个监控实例（如设备上的一个接口）。
type Instance struct {
	ID           int64             `json:"id"`
	DeviceID     int64             `json:"device_id"`
	Group        string            `json:"group"`
	Key          string            `json:"key"`
	Labels       map[string]string `json:"labels"`
	DiscoveredAt time.Time         `json:"discovered_at"`
	LastSeen     time.Time         `json:"last_seen"`
}

// SampleKind 区分数值样本与文本样本（string 类型指标）。
type SampleKind int

const (
	// SampleNumeric 为数值样本。
	SampleNumeric SampleKind = iota
	// SampleText 为文本样本。
	SampleText
)

// Sample 是一条处理后的样本。数值样本填 Value，文本样本填 TextValue。
// SeriesKey 形如 "d1/interfaces/ifHCInOctets/2"（设备/组/指标/实例索引）。
type Sample struct {
	SeriesKey string            `json:"series_key"`
	Kind      SampleKind        `json:"kind"`
	TS        time.Time         `json:"ts"`
	Value     float64           `json:"value"`
	TextValue string            `json:"text_value"`
	Labels    map[string]string `json:"labels"`
}
