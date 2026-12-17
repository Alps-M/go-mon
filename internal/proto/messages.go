// Package proto 定义 agent 与 hub 之间的消息结构。
//
// M1 中内置 agent 经进程内直调上传这些消息；M2 的 WebSocket / SSH 两种
// 传输层（见 docs/design-proposal.md §5.1）以同一组结构序列化传输，
// 字段变更需保持向后兼容。
package proto

import (
	"encoding/json"
	"time"

	"go-mon/internal/domain"
)

// SampleBatch 是一个采集轮产出的批量时序样本。
type SampleBatch struct {
	DeviceID int64           `json:"device_id"`
	AgentID  int64           `json:"agent_id"`
	Samples  []domain.Sample `json:"samples"`
}

// MetricIssue 描述单个指标持续静默：到期触发采集却无样本产出（对齐 Zabbix
// nodata 内部监控思路）。agent 侧持续静默超过阈值后随 RealtimeUpdate 上报，
// hub 登记供前端统一警示，恢复后随空清单自动清除。
type MetricIssue struct {
	Group  string    `json:"group"`
	Symbol string    `json:"symbol"`
	Reason string    `json:"reason"`
	Since  time.Time `json:"since"`
}

// RealtimeUpdate 携带设备当前状态与各 series 最新值，供 hub 推送 SSE 与更新设备表。
type RealtimeUpdate struct {
	DeviceID  int64               `json:"device_id"`
	AgentID   int64               `json:"agent_id"`
	Status    domain.DeviceStatus `json:"status"`
	LastError string              `json:"last_error,omitempty"`
	At        time.Time           `json:"at"`
	Samples   []domain.Sample     `json:"samples"`
	// Group 本轮上报所属采集组（runner 按组提交）；空 = 非分组上报
	// （hostmon、失败上报等），采集异常同步跳过。新增字段对旧报文向后兼容。
	Group string `json:"group,omitempty"`
	// MetricIssues 本组持续静默的指标清单；空列表 = 无异常（hub 清除该组登记）。
	MetricIssues []MetricIssue `json:"metric_issues,omitempty"`
}

// InstanceSnapshot 是一个监控实例的静态快照。
type InstanceSnapshot struct {
	Key    string            `json:"key"`
	Labels map[string]string `json:"labels"`
}

// InstanceSet 是一组指标在当前采集轮发现的全量实例集合。
type InstanceSet struct {
	DeviceID  int64              `json:"device_id"`
	AgentID   int64              `json:"agent_id"`
	Group     string             `json:"group"`
	Instances []InstanceSnapshot `json:"instances"`
}

// NeighborsReport 是 agent 周期轮询 LLDP 后上报的邻居快照（整改 F-3）。
// hub 以快照语义整体替换该设备的邻居清单；不支持 LLDP 的设备不上报（保留旧快照）。
type NeighborsReport struct {
	DeviceID  int64                 `json:"device_id"`
	AgentID   int64                 `json:"agent_id"`
	Neighbors []domain.LLDPNeighbor `json:"neighbors"`
}

// Envelope 是 agent↔hub WebSocket 的消息封套：Type 字段路由，
// Data 为对应载荷的 JSON 编码。
type Envelope struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data,omitempty"`
	// Enc 会话加密标志：true 时 Data 为空、EncData 携带 b64(nonce||AES-256-GCM 密文)，
	// AAD=Type。明文兼容路径（旧 agent/hub）仍用 Data。
	Enc     bool   `json:"enc,omitempty"`
	EncData string `json:"enc_data,omitempty"`
}

// 消息类型常量（agent → hub / hub → agent 双向）。
const (
	// 认证与生命周期
	MsgHello     = "hello"     // agent → hub：携带 token 与版本，首条消息
	MsgWelcome   = "welcome"   // hub → agent：认证通过，附 agent_id
	MsgHeartbeat = "heartbeat" // agent → hub：周期心跳
	MsgPing      = "ping"      // hub → agent：应用层探测
	// 配置
	MsgPlan    = "plan"     // hub → agent：下发采集计划
	MsgPlanAck = "plan_ack" // agent → hub：确认已应用计划版本
	// 测试
	MsgTestReq          = "test_req"
	MsgWalkReq          = "walk_req"  // hub → agent：OID 子树遍历请求（F-14 Walk 浏览器）
	MsgDiscoverReq      = "discover_req"
	MsgDiscoverResp     = "discover_resp"
	MsgNeighbors        = "neighbors" // agent → hub：LLDP 邻居快照（整改 F-3）
	MsgDiscoverProgress = "discover_progress" // hub → agent：连通性测试请求
	MsgTestResp         = "test_resp"         // agent → hub：连通性测试结果
	MsgWalkResp         = "walk_resp"         // agent → hub：OID 子树遍历结果
	// 数据
	MsgSamples   = "samples"   // agent → hub：批量时序样本
	MsgRealtime  = "realtime"  // agent → hub：设备状态与最新值
	MsgInstances = "instances" // agent → hub：实例集合
	MsgStats     = "stats"     // agent → hub：代理运行统计（设备数/指标数/采集速率/队列/内存）
	// MsgHostCtl 是 hub → agent 的主机自监控控制消息（agent 页面“编辑”表单
	// 开关主机采集 / 调整间隔时下发；另一条欢迎消息后也会立即下发一次初始值，
	// agent 侧以该消息为准启停 hostmon 采集器）。
	MsgHostCtl = "host_ctl"
	// MsgUpgradeReq 是 hub → agent 的自升级指令（整改 F-7）：agent 下载 hub
	// 当前分发二进制（/download/agent，自身 token 鉴权）、原子替换自身可执行
	// 文件后回报 upgrade_ack，随即退出由进程管理器（systemd 等）拉起新版本。
	MsgUpgradeReq = "upgrade_req"
	// MsgUpgradeAck 是 agent → hub 的自升级回报：OK=true 表示替换完成、进程
	// 即将退出重启；OK=false 时 Error 携带失败原因（旧版继续运行）。
	MsgUpgradeAck = "upgrade_ack"
)

// Hello 是 agent 认证载荷。Token 为 hub 生成的一次性明文（传输层 TLS 内）。
// Hostname 非空表示 agent 侧未关闭主机自监控（GOMON_AGENT_HOST_MONITOR）；
// hub 再按页面开关（agents.host_monitor）决定是否创建 host 设备：
// 开启时幂等创建并回传 Welcome.HostDeviceID，随后以 MsgHostCtl 下发启停指令。
type Hello struct {
	Token   string `json:"token"`
	Version string `json:"version"`
	// Capabilities 声明 agent 支持的可选能力（逗号语义的分片由 hub 逐项匹配），
	// 目前仅 "upgrade"（自升级，F-7）。hub 据此前置校验升级指令——旧版 agent
	// 收到 upgrade_req 只会静默忽略（等待超时），显式声明可立即给出明确错误。
	Capabilities []string `json:"capabilities,omitempty"`
	// Crypto 会话加密协商（可选；nil=旧 agent 明文）。
	Crypto   *HelloCrypto `json:"crypto,omitempty"`
	Hostname string       `json:"hostname,omitempty"` // 主机自监控开启标志 + 设备命名
	OS       string       `json:"os,omitempty"`       // runtime.GOOS（事件日志用）
	// SysInfo 是所在机器的静态系统信息（发行版/内核/架构/agent 版本），
	// 主机自监控开启时携带；hub 存入 devices.sys_info 供主机信息面板展示。
	SysInfo *domain.HostSysInfo `json:"sys_info,omitempty"`
}

// Welcome 是认证通过后的确认载荷。
type Welcome struct {
	AgentID      int64  `json:"agent_id"`
	Name         string `json:"name"`
	HostDeviceID int64  `json:"host_device_id,omitempty"` // 主机自监控设备（开关开启时返回）
	// Crypto 加密确认：ecdh_pub=hub 公钥、crypto=选定算法；空=明文兼容。
	Crypto *WelcomeCrypto `json:"crypto,omitempty"`
}

// HostCtl 是 hub → agent 的主机自监控控制载荷（MsgHostCtl）。
// Enabled=false 停止 hostmon；Enabled=true 且 DeviceID>0 时启动（或按
// IntervalSec 变化重建）。认证后 hub 立即下发一次初始值作为唯一事实来源。
type HostCtl struct {
	Enabled     bool  `json:"enabled"`
	DeviceID    int64 `json:"device_id"`
	IntervalSec int   `json:"interval_sec,omitempty"` // <=0 表示沿用 agent 本地默认
}

// UpgradeRequest 是 hub → agent 的自升级指令载荷（MsgUpgradeReq）。
// Version 为 hub 当前构建版本（信息性，供日志与 ack 回显）；agent 实际下载
// /download/agent 返回的当前分发二进制——两端版本一致由「同一构建批次」保证。
type UpgradeRequest struct {
	Version string `json:"version"`
}

// UpgradeAck 是 agent 对自升级指令的回报载荷（MsgUpgradeAck）。
// OK=true 表示二进制已原子替换完成、进程即将退出等待进程管理器拉起；
// OK=false 表示下载/写入/替换失败，进程继续以旧版运行，Error 携带原因。
type UpgradeAck struct {
	Version string `json:"version"`
	OK      bool   `json:"ok"`
	Error   string `json:"error,omitempty"`
}

// Heartbeat 是心跳载荷。
type Heartbeat struct {
	At time.Time `json:"at"`
}

// PlanPayload 是下发给 agent 的采集计划集合。Version 为配置指纹，
// agent 用于判断是否需要重建 runner。
// ValidDeviceIDs 是 hub 侧全部有效设备 ID（含其他 agent 的设备）——
// agent 补传断链缓冲时丢弃不在集合内的消息（设备已被删除）。
type PlanPayload struct {
	Version        string                  `json:"version"`
	Plans          []domain.CollectionPlan `json:"plans"`
	ValidDeviceIDs []int64                 `json:"valid_device_ids,omitempty"`
}

// PlanAck 是 agent 应用计划后的确认。
type PlanAck struct {
	Version string    `json:"version"`
	At      time.Time `json:"at"`
}

// TestRequest 是 hub 发给 agent 的连通性测试请求。
// Agent 根据自身已有的采集计划查找设备参数并执行探测。
type TestRequest struct {
	DeviceID int64 `json:"device_id"`
}

// TestResponse 是 agent 返回的测试结果。
type TestResponse struct {
	DeviceID  int64  `json:"device_id"`
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	SysName   string `json:"sys_name,omitempty"`
	SysDescr  string `json:"sys_descr,omitempty"`
	Error     string `json:"error,omitempty"`
}

// WalkRequest 是 hub 发给 agent 的 OID 子树遍历请求（F-14 Walk 浏览器）。
// Agent 根据自身已有的采集计划查找设备参数并执行 GETBULK 遍历。
type WalkRequest struct {
	ReqID    string `json:"req_id"` // 关联应答（多 walk 并发时按 ReqID 匹配）
	DeviceID int64  `json:"device_id"`
	Root     string `json:"root"` // 起始 OID（含前导点）
	Limit    int    `json:"limit"`
}

// WalkRow 是 walk 结果的一行原始数据：完整 OID（无前导点）、类型名与文本值。
type WalkRow struct {
	OID   string `json:"oid"`
	Type  string `json:"type"`
	Value string `json:"value"`
}

// WalkResponse 是 agent 返回的遍历结果。Error 非空时 Rows 可能为部分结果。
type WalkResponse struct {
	ReqID     string    `json:"req_id"`
	DeviceID  int64     `json:"device_id"`
	Rows      []WalkRow `json:"rows,omitempty"`
	Truncated bool      `json:"truncated"`
	LatencyMS int64     `json:"latency_ms"`
	Error     string    `json:"error,omitempty"`
}

// DiscoverRequest 是 hub 发给 agent 的网段发现请求。
type DiscoverRequest struct {
	TaskID    string `json:"task_id"`
	CIDR      string `json:"cidr"`
	Community string `json:"community"`
	Port      int    `json:"port"`
	TimeoutMS int    `json:"timeout_ms,omitempty"` // 单 IP 探测超时；0 使用 agent 默认值
}

// DiscoverProgress 是 agent 上报的发现进度。
type DiscoverProgress struct {
	TaskID  string             `json:"task_id"`
	Total   int                `json:"total"`             // 总 IP 数
	Scanned int                `json:"scanned"`           // 已扫描数
	Found   int                `json:"found"`             // 已发现 SNMP 设备数
	Done    bool               `json:"done"`              // 是否完成
	Devices []DiscoveredDevice `json:"devices,omitempty"` // 实时已发现设备
}

// DiscoverResponse 是 agent 返回的发现结果。
type DiscoverResponse struct {
	TaskID  string             `json:"task_id"`
	Devices []DiscoveredDevice `json:"devices"`
}

// DiscoveredDevice 是发现的一台设备。
type DiscoveredDevice struct {
	IP          string `json:"ip"`
	SysName     string `json:"sys_name,omitempty"`
	SysDescr    string `json:"sys_descr,omitempty"`
	SysObjectID string `json:"sys_object_id,omitempty"`
}

// StatsReport 是 agent 定期上报的运行统计（类似 Zabbix proxy 的统计信息）。
// 每 30 秒随心跳一起发送，hub 存入 agents 表供 UI 展示。
type StatsReport struct {
	DevicesMonitored int     `json:"devices_monitored"` // 正在采集的设备数
	SeriesCount      int     `json:"series_count"`      // 当轮采集的 series 总数（指标实例数）
	ItemsCollected   int64   `json:"items_collected"`   // 自启动以来累计采集的指标值数
	ValuesPerSec     float64 `json:"values_per_sec"`    // 最近一个统计周期内的每秒采集值数
	QueueSize        int     `json:"queue_size"`        // 断链缓冲队列待发消息数（0=无积压）
	SpoolSizeKB      float64 `json:"spool_size_kb"`     // 断链缓冲文件占用（KB，内存库为 0）
	SpoolEarliestAt  int64   `json:"spool_earliest_at"` // 缓冲最早记录的 Unix 时间戳（0=空）
	MemAllocMB       float64 `json:"mem_alloc_mb"`      // Go runtime 堆内存（MB）
	Goroutines       int     `json:"goroutines"`        // goroutine 数
	CollectErrors    int64   `json:"collect_errors"`    // 自启动以来采集错误总数
	LastCollectAt    int64   `json:"last_collect_at"`   // 最近一次采集的 Unix 时间戳
	UptimeSec        int64   `json:"uptime_sec"`        // agent 进程运行时长（秒）
}
