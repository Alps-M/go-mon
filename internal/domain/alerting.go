package domain

import "time"

// ---------------------------------------------------------------------------
// 告警渠道（Channel）：通知传输层，独立于规则。
// 参考同类项目：Zabbix Media Type、Alertmanager Receiver、夜莺通知渠道。
// 一个渠道 = 一种传输方式（webhook/钉钉/飞书/企微/邮件），规则通过动作引用渠道。
// ---------------------------------------------------------------------------

// AlertChannel 是一条通知渠道配置。
// 消息模板对齐 Zabbix Media Type 的 Message Templates：渠道级预置四类场景模板
// （问题/恢复/更新/自动发现），动作为空时按场景回退渠道模板，再回退内置默认。
type AlertChannel struct {
	ID     int64         `json:"id"`
	Name   string        `json:"name"`
	Type   string        `json:"type"`   // webhook | dingtalk | feishu | wechat | email
	Config ChannelConfig `json:"config"` // 各类型配置（URL/secret/at/SMTP）
	// 渠道级场景消息模板（Zabbix 宏风格，空=用内置默认；动作模板优先于渠道模板）。
	MsgProblemTitle  string `json:"msg_problem_title"`
	MsgProblemBody   string `json:"msg_problem_body"`
	MsgRecoveryTitle string `json:"msg_recovery_title"`
	MsgRecoveryBody  string `json:"msg_recovery_body"`
	MsgUpdateTitle   string `json:"msg_update_title"`
	MsgUpdateBody    string `json:"msg_update_body"`
	// AttachGraph 是否随消息附告警图（邮件内嵌 PNG；false=纯文本/HTML 不带图）。
	// 默认 true（历史行为恒附带；操作步骤 GraphMode=off 仍可按操作关闭）。
	AttachGraph bool      `json:"attach_graph"`
	Enabled     bool      `json:"enabled"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// ChannelConfig 是渠道配置（JSONB 存储，按 type 解析）。
// webhook:    { "url": "https://...", "secret": "可选签名" }
// dingtalk:   { "url": "https://oapi.dingtalk.com/robot/send?access_token=xxx", "secret": "SEC..." }
// feishu:     { "url": "https://open.feishu.cn/open-apis/bot/v2/hook/xxx", "secret": "可选校验" }
// wechat:     { "url": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=xxx" }
// email:      { "smtp_host": "...", "smtp_port": 465, "username": "...", "password": "...", "from": "...", "to": ["..."] }
type ChannelConfig map[string]any

// 渠道类型常量。
const (
	ChannelTypeWebhook  = "webhook"
	ChannelTypeDingTalk = "dingtalk"
	ChannelTypeFeishu   = "feishu"
	ChannelTypeWeChat   = "wechat"
	ChannelTypeEmail    = "email"
)

// ---------------------------------------------------------------------------
// 告警动作（Action）：规则命中后"做什么"的编排层。
// 参考同类项目：Zabbix Action（事件源→条件→操作步骤）、Alertmanager routing。
// 动作按事件源（触发器/自动发现）+ 条件列表匹配事件，
// 决定经哪些渠道发送、重复多久一次、延迟多久执行。
// ---------------------------------------------------------------------------

// 告警动作事件源常量（对齐 Zabbix action 事件源：Triggers / Discovery）。
const (
	EventSourceTrigger   = "trigger"   // 触发器动作（trigger firing/resolved 事件）
	EventSourceDiscovery = "discovery" // 自动发现动作（发现设备 / agent 自注册事件）
)

// ActionCondition 是动作匹配条件的一行（对齐 Zabbix action condition）。
// 多条件按 CalcType 组合：all=全部满足（AND），any=任一满足（OR）。
type ActionCondition struct {
	Type  string `json:"type"`  // severity|device_group|group_name|template_name|rule_name|target|agent
	Op    string `json:"op"`    // eq|neq|ge|like（ge 仅对 severity 有意义：>= 该级别）
	Value string `json:"value"` // 条件值
}

// 条件类型常量（触发器事件源）。
const (
	CondTypeSeverity     = "severity"      // 触发器严重级别（eq/neq/ge）
	CondTypeDeviceGroup  = "device_group"  // 设备组名
	CondTypeGroupName    = "group_name"    // 采集组名
	CondTypeTemplateName = "template_name" // 关联采集模板名
	CondTypeRuleName     = "rule_name"     // 触发器名称（like 包含）
)

// 条件类型常量（自动发现事件源）。
const (
	CondTypeTarget = "target" // 发现目标（网段/IP，like 包含）
	CondTypeAgent  = "agent"  // 执行发现的 agent 名（eq/like）
	CondTypeHost   = "host"   // 发现的设备名/地址（like 包含）
)

// ActionOperation 是动作的一个操作步骤（对齐 Zabbix action operation）。
// Delay 为事件发生后延迟多久执行（0=立即）；Interval 非空时在问题（firing）
// 期间每间隔重复执行；ChannelIDs 是发送的渠道列表（并发）。
// 仅支持通知类操作（notify）——本系统无远程命令执行语义。
type ActionOperation struct {
	Type       string  `json:"type"`                // notify（当前唯一类型）
	Delay      string  `json:"delay,omitempty"`     // 延迟（如 0s/15m/1h），空=立即
	Interval   string  `json:"interval,omitempty"`  // 问题期间重复间隔（如 30m），空=只执行一次
	ChannelIDs []int64 `json:"channel_ids"`         // 发送渠道列表
	MsgTitle   string  `json:"msg_title,omitempty"` // 按场景覆盖消息标题（空=动作级/渠道级/内置回退）
	MsgBody    string  `json:"msg_body,omitempty"`  // 按场景覆盖消息正文
	// GraphMode 邮件附带告警图表开关："on" 附带 / "off" 不附带 / 空=渠道默认（附带）。
	// 渲染为 PNG 内嵌（对齐 Zabbix/Grafana；SVG 邮件客户端普遍不支持）。
	GraphMode string `json:"graph_mode,omitempty"`
	// GraphWindow 图表时间窗（如 30m/1h/3h/6h/24h，空=默认 1h）。
	GraphWindow string `json:"graph_window,omitempty"`
}

// AlertAction 是一条告警动作配置。
type AlertAction struct {
	ID                 int64             `json:"id"`
	Name               string            `json:"name"`
	EventSource        string            `json:"event_source"`         // trigger|discovery（对齐 Zabbix 事件源）
	Conditions         []ActionCondition `json:"conditions"`           // 匹配条件列表（空=匹配全部事件）
	CalcType           string            `json:"calc_type"`            // all|any（多条件组合方式）
	Operations         []ActionOperation `json:"operations"`           // 操作步骤列表
	Match              ActionMatch       `json:"match"`                // 旧版单条件（只读兼容，新写入存 Conditions）
	ChannelIDs         []int64           `json:"channel_ids"`          // 旧版：触发时发送的渠道列表（兼容读取）
	SendInterval       string            `json:"send_interval"`        // 旧版：firing 期间重复发送间隔
	EscalateAfter      string            `json:"escalate_after"`       // 旧版：firing 持续多久后升级
	EscalateChannelIDs []int64           `json:"escalate_channel_ids"` // 旧版：升级渠道列表
	// 场景消息模板（Zabbix 宏风格 {{ITEM.VALUE}} 等，空=内置默认模板）。
	// 参考 Zabbix action operation 的 media type 分类：
	//   Problem = 触发器变 PROBLEM（首次触发）
	//   Recovery = 触发器变 RESOLVED（恢复）
	//   Update = 问题持续/升级（send_interval 重发或 escalate_after 升级时）
	//   Discovery = 自动发现新设备
	MsgProblemTitle  string `json:"msg_problem_title"`
	MsgProblemBody   string `json:"msg_problem_body"`
	MsgRecoveryTitle string `json:"msg_recovery_title"`
	MsgRecoveryBody  string `json:"msg_recovery_body"`
	MsgUpdateTitle   string `json:"msg_update_title"`
	MsgUpdateBody    string `json:"msg_update_body"`
	// 兼容旧字段（MsgTitle/MsgBody 已废弃，保留读取以防旧数据）
	MsgTitle  string    `json:"msg_title,omitempty"`
	MsgBody   string    `json:"msg_body,omitempty"`
	Enabled   bool      `json:"enabled"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// 操作延迟常量：Delay 空或 "0"/"0s" 都视为立即执行。
const OpTypeNotify = "notify"

// EffectiveOperations 返回动作的有效操作列表：operations 非空直接用；
// 为空时从旧字段合成单步操作（旧数据兼容，不落库）。
func (a *AlertAction) EffectiveOperations() []ActionOperation {
	if len(a.Operations) > 0 {
		return a.Operations
	}
	ops := []ActionOperation{}
	if len(a.ChannelIDs) > 0 {
		ops = append(ops, ActionOperation{
			Type: OpTypeNotify, ChannelIDs: a.ChannelIDs, Interval: a.SendInterval,
		})
	}
	if a.EscalateAfter != "" && len(a.EscalateChannelIDs) > 0 {
		ops = append(ops, ActionOperation{
			Type: OpTypeNotify, Delay: a.EscalateAfter, Interval: a.SendInterval,
			ChannelIDs: a.EscalateChannelIDs,
		})
	}
	return ops
}

// EffectiveConditions 返回动作的有效条件列表：conditions 非空直接用；
// 为空时从旧版 Match 合成（旧数据兼容，不落库）。
func (a *AlertAction) EffectiveConditions() []ActionCondition {
	if len(a.Conditions) > 0 {
		return a.Conditions
	}
	var conds []ActionCondition
	m := a.Match
	if m.Severity != "" {
		conds = append(conds, ActionCondition{Type: CondTypeSeverity, Op: "eq", Value: m.Severity})
	}
	if m.DeviceGroup != "" {
		conds = append(conds, ActionCondition{Type: CondTypeDeviceGroup, Op: "eq", Value: m.DeviceGroup})
	}
	if m.GroupName != "" {
		conds = append(conds, ActionCondition{Type: CondTypeGroupName, Op: "eq", Value: m.GroupName})
	}
	return conds
}

// ActionMatch 是动作匹配条件（空字段=不限）。
// 多条件 AND 组合：严重级别 + 设备组 + 采集组同时匹配才命中。
type ActionMatch struct {
	Severity    string `json:"severity,omitempty"`     // info|warning|average|high|critical
	DeviceGroup string `json:"device_group,omitempty"` // 设备组名
	GroupName   string `json:"group_name,omitempty"`   // 采集组名
}

// ---------------------------------------------------------------------------
// 告警规则（Rule / Trigger）：定义"什么条件触发"。
// 参考同类项目：Zabbix Trigger Expression、Prometheus alerting rule。
// 迭代1 保留单阈值兼容，后续迭代扩展为表达式。
// ---------------------------------------------------------------------------

// AlertRule 是一条告警规则（触发器）：对匹配的 series 实时值做条件判断。
// 触发器支持两种配置形态（参考 Zabbix trigger）：
//  1. 简单阈值：Operator + Threshold（向后兼容，如 ifHCInOctets > 80）
//  2. 表达式：Expr 引用多个指标做运算（如 ifHCInOctets * 8 / ifhighspeed / 1e6 > 80）
//     可选 RecoveryExpr 恢复条件（滞后区防抖动，如 < 70）
//
// ForDuration 为持续时间窗口（秒），条件持续满足该时长才 firing。
type AlertRule struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	GroupName string  `json:"group_name"` // 匹配的采集组名；空 = 不限
	Symbol    string  `json:"symbol"`     // 匹配的指标名
	Operator  string  `json:"operator"`   // gt|lt|gte|lte|eq|neq（简单阈值模式）
	Threshold float64 `json:"threshold"`  // 简单阈值
	ForCycles int     `json:"for_cycles"` // 连续满足 N 次评估才触发（旧字段，保留兼容）
	// ForDuration 持续时间窗口（秒），0 时回退 ForCycles × 评估周期。
	ForDuration int `json:"for_duration,omitempty"`
	// TemplateID 关联的采集模板（参考 Zabbix：触发器定义在模板上）。
	// 关联后编辑触发器可直接引用模板中的采集组/指标宏（{{group.symbol}}）。
	TemplateID *int64 `json:"template_id,omitempty"`
	// TemplateName 冗余展示（列表页显示模板名，避免联查）。
	TemplateName string `json:"template_name,omitempty"`
	// Expr 表达式模式（非空时优先于 Operator+Threshold）：
	//   引用 {{GROUP.SYMBOL}} 形式的占位（评估时按 series 填实际值），
	//   如 {{interfaces.ifHCInOctets}} * 8 / {{interfaces.ifhighspeed}} / 1e6 > 80
	Expr string `json:"expr,omitempty"`
	// OK 事件生成模式（Zabbix OK event generation）：
	//   expression（默认，条件不满足即恢复）/ recovery_expression（恢复表达式滞后区）/ none（仅手动关闭）
	RecoveryMode string `json:"recovery_mode,omitempty"`
	// RecoveryExpr 恢复表达式（仅 recovery_expression 模式生效，防抖动滞后区）：
	//   如 avg({{interfaces.ifInUtilPct}},5m) < 70
	RecoveryExpr string `json:"recovery_expr,omitempty"`
	// ManualClose 允许手动关闭问题（Zabbix Allow manual close）；none 模式强制允许。
	ManualClose bool `json:"manual_close,omitempty"`
	// GraphWindow 触发器级图形时间窗（"5m"/"1h"…，空=跟随动作/默认 1h）；
	// 模板触发器同步时从 TemplateTrigger.GraphWindow 复制。
	GraphWindow string `json:"graph_window,omitempty"`
	// Multiple 多实例是否任一满足即触发（true=任一实例满足即告警；false=全部满足才告警，默认 true）
	Severity string `json:"severity"` // info|warning|average|high|critical
	Enabled  bool   `json:"enabled"`
	// 迭代1：保留 webhook_url 字段做兼容（存量规则迁移期间仍可用），
	// 新规则通过动作(Action)引用渠道，webhook_url 留空。
	WebhookURL string    `json:"webhook_url,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// AlertEvent 是一条告警事件的持久化状态。
type AlertEvent struct {
	ID        int64  `json:"id"`
	RuleID    int64  `json:"rule_id"`
	DeviceID  int64  `json:"device_id"`
	SeriesKey string `json:"series_key"`
	// MetricLabel 为可读指标名（组/符号 [实例标签]，如 interfaces/ifOperStatus
	// [GigabitEthernet1/0/18]），由问题列表接口实时翻译；series_key 尾段是
	// ifIndex/MAC 等内部索引，直接展示难以定位是哪个接口出的问题。
	MetricLabel string     `json:"metric_label,omitempty"`
	State       string     `json:"state"` // pending | firing | resolved
	Value       *float64   `json:"value"`
	StartedAt   time.Time  `json:"started_at"`
	ResolvedAt  *time.Time `json:"resolved_at"`
	// LastNotifiedAt 记录上次通知时间，用于 send_interval 重复发送抑制。
	LastNotifiedAt *time.Time `json:"last_notified_at,omitempty"`
	// NotifyCount 已通知次数（含升级）。
	NotifyCount int `json:"notify_count,omitempty"`
	// 人工确认（Zabbix acknowledge 语义）：认领人/时间/备注，不改变事件状态。
	AckBy   string     `json:"ack_by,omitempty"`
	AckAt   *time.Time `json:"ack_at,omitempty"`
	AckNote string     `json:"ack_note,omitempty"`
	// RuleName / Severity 为出口注释字段：仅 annotations 视图（图表告警标记，F-1）
	// JOIN alert_rules 填充，供前端标记着色与悬停标题；列表接口不填避免额外联查。
	RuleName string `json:"rule_name,omitempty"`
	Severity string `json:"severity,omitempty"`
}

// 告警严重级别常量（对齐 Zabbix 五级）。
const (
	AlertSeverityInfo     = "info"
	AlertSeverityWarning  = "warning"
	AlertSeverityAverage  = "average"
	AlertSeverityHigh     = "high"
	AlertSeverityCritical = "critical"
)

// 告警状态常量。
const (
	AlertStatePending  = "pending"
	AlertStateFiring   = "firing"
	AlertStateResolved = "resolved"
)

// 告警操作符常量。
const (
	AlertOpGTE = "gte"
	AlertOpGT  = "gt"
	AlertOpLTE = "lte"
	AlertOpLT  = "lt"
	AlertOpEQ  = "eq"
	AlertOpNEQ = "neq"
)

// AlertPayload 是发送给渠道的统一通知载荷（各适配器据此渲染消息）。
type AlertPayload struct {
	RuleName string `json:"rule_name"`
	Severity string `json:"severity"`
	State    string `json:"state"` // firing | resolved
	// Scene 标识通知场景（参考 Zabbix operation 类型）：
	//   problem | recovery | update | discovery
	// 引擎按场景从动作模板选对应标题/正文渲染。
	Scene      string   `json:"scene,omitempty"`
	DeviceName string   `json:"device_name"`
	DeviceHost string   `json:"device_host"`
	GroupName  string   `json:"group_name"`
	SeriesKey  string   `json:"series_key"`
	Instance   string   `json:"instance"` // 实例展示名（如 GigabitEthernet0/0/0）
	Value      *float64 `json:"value"`
	Threshold  float64  `json:"threshold"`
	Operator   string   `json:"operator"`
	// Expr 表达式模式时的表达式（消息展示用）。
	Expr      string    `json:"expr,omitempty"`
	Timestamp time.Time `json:"timestamp"`
	// Summary 一句话摘要（各渠道消息首行），如"设备 ap 的 GE0/0/0 入流量利用率 95.2% 超过阈值 80%"。
	Summary string `json:"summary"`
	// Duration 触发时为持续满足时长，恢复时为告警总时长。
	Duration string `json:"duration,omitempty"`
	// GraphURL 告警图表链接（指向设备详情页），IM 渠道消息附带。
	GraphURL string `json:"graph_url,omitempty"`
	// DeviceID 用于构造 GraphURL。
	DeviceID int64 `json:"device_id,omitempty"`
	// MessageTitle/MessageBody 按动作的消息模板（Zabbix 宏）预渲染后的标题/正文，
	// 渠道发送优先使用；空则用各渠道内置默认格式。
	MessageTitle string `json:"message_title,omitempty"`
	MessageBody  string `json:"message_body,omitempty"`
	// Points 触发指标时间窗的数据点（邮件附图用，约 60+ 点）。
	Points []AlertPoint `json:"points,omitempty"`
	// PrebuiltChart 已渲染好的合并图形 PNG（报表推送多面板用）；邮件渠道优先内嵌它。
	PrebuiltChart []byte `json:"-"`
	// SeriesUnit 数据表数值单位（bps/% 等）。
	SeriesUnit string `json:"series_unit,omitempty"`
	// SummaryRows 统计表格（邮件富文本渲染）：每行 [实例, 指标, 当前, 平均, 最大, 最小]。
	SummaryRows [][]string `json:"summary_rows,omitempty"`
	// Discovery 自动发现事件扩展字段（Scene=discovery 时填充）。
	DiscoveryTarget  string `json:"discovery_target,omitempty"`  // 发现目标（网段）
	DiscoveryAgent   string `json:"discovery_agent,omitempty"`   // 执行发现的 agent 名
	DiscoveryDevices string `json:"discovery_devices,omitempty"` // 发现设备概览（多行文本）
}

// AlertPoint 是告警图表的一个数据点。
type AlertPoint struct {
	TS int64   `json:"ts"`
	V  float64 `json:"v"`
}

// 告警场景常量（对齐 Zabbix action operation 类型）。
const (
	AlertSceneProblem   = "problem"   // 触发器变 PROBLEM
	AlertSceneRecovery  = "recovery"  // 触发器变 RESOLVED
	AlertSceneUpdate    = "update"    // 问题持续/升级重发
	AlertSceneDiscovery = "discovery" // 自动发现
)

// AlertMaintenance 是告警静默窗口（Zabbix maintenance 简化版）：
// 窗口期内命中对象的通知被引擎抑制，事件照常记录，恢复后可回溯。
// RepeatMode 支持循环排程：空=一次性窗口；daily/weekly 按 StartAt 的时钟时刻
// 周期开窗（时长 EndAt-StartAt），RepeatUntil 非空时循环在该时刻后停止。
type AlertMaintenance struct {
	ID         int64      `json:"id"`
	ScopeType  string     `json:"scope_type"` // device | rule
	ScopeID    int64      `json:"scope_id"`
	ScopeName  string     `json:"scope_name"`
	StartAt    time.Time  `json:"start_at"`
	EndAt      time.Time  `json:"end_at"`
	RepeatMode string     `json:"repeat_mode,omitempty"` // '' | daily | weekly
	RepeatUntil *time.Time `json:"repeat_until,omitempty"`
	Note       string     `json:"note"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
}

// 静默窗口循环模式常量。
const (
	MaintRepeatNone   = ""       // 一次性窗口
	MaintRepeatDaily  = "daily"  // 每天同时刻开窗
	MaintRepeatWeekly = "weekly" // 每周同星期几同时刻开窗
)

// 静默对象类型常量。
const (
	MaintScopeDevice = "device"
	MaintScopeRule   = "rule"
)

// MaintenanceActive 判断 now 时刻是否处于该窗口的静默期。
// 一次性窗口（RepeatMode 空）直接区间判定；daily/weekly 循环窗口按锚点算法
// 回推最近一次开窗时刻：当天（weekly 为本周同星期几）的 StartAt 时钟时刻，
// now 早于该锚点则再回退一天/一周；now ∈ [anchor, anchor+时长) 即静默中。
// RepeatUntil 非空时，now 到达该时刻后循环停止。
func MaintenanceActive(m AlertMaintenance, now time.Time) bool {
	if now.Before(m.StartAt) {
		return false // 循环从 StartAt 起效（首次开始前不静默）
	}
	if m.RepeatMode == MaintRepeatNone {
		return now.Before(m.EndAt)
	}
	if m.RepeatUntil != nil && !now.Before(*m.RepeatUntil) {
		return false
	}
	dur := m.EndAt.Sub(m.StartAt)
	if dur <= 0 {
		return false
	}
	start := m.StartAt.In(now.Location())
	clock := func(d time.Time) time.Time {
		return time.Date(now.Year(), now.Month(), now.Day(), d.Hour(), d.Minute(), d.Second(), 0, now.Location())
	}
	var anchor time.Time
	switch m.RepeatMode {
	case MaintRepeatDaily:
		anchor = clock(start)
		if now.Before(anchor) {
			anchor = anchor.AddDate(0, 0, -1)
		}
	case MaintRepeatWeekly:
		anchor = clock(start)
		daysBack := (int(now.Weekday()) - int(start.Weekday()) + 7) % 7
		anchor = anchor.AddDate(0, 0, -daysBack)
	default:
		return false // 未知模式不静默（防脏数据放行）
	}
	return !now.Before(anchor) && now.Before(anchor.Add(dur))
}

// DashboardStats 是总览页一次性返回的统计快照。
type DashboardStats struct {
	DeviceTotal       int64             `json:"device_total"`
	DeviceAvailable   int64             `json:"device_available"`
	DeviceUnreachable int64             `json:"device_unreachable"`
	DeviceUnknown     int64             `json:"device_unknown"`
	AgentTotal        int64             `json:"agent_total"`
	AgentOnline       int64             `json:"agent_online"`
	AlertPending      int64             `json:"alert_pending"`
	AlertBySeverity   map[string]int64  `json:"alert_by_severity"` // severity -> 活跃事件数
	RecentEvents      []AlertEventNamed `json:"recent_events"`     // 最近活跃事件（带规则/设备名）
}

// AlertEventNamed 是带规则/设备名的告警事件（总览页最近告警列表用）。
type AlertEventNamed struct {
	AlertEvent
	RuleName   string `json:"rule_name"`
	DeviceName string `json:"device_name"`
}

// AvailabilityStat 是单设备在统计窗口内的可用性统计。
type AvailabilityStat struct {
	DeviceID   int64        `json:"device_id"`
	DeviceName string       `json:"device_name"`
	Host       string       `json:"host,omitempty"`
	UpSec      float64      `json:"up_sec"` // 窗口内可用时长（秒）
	TotalSec   float64      `json:"total_sec"`
	UpRatio    float64      `json:"up_ratio"` // 0~1，保留两位小数
	Current    DeviceStatus `json:"current"`
}
