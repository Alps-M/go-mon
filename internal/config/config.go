// Package config 加载并校验 hub 进程配置。配置来源为环境变量，
// 所有字段提供可直接运行的默认值。
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// HubConfig 是 hub 进程的全部运行配置。
type HubConfig struct {
	// DatabaseURL 是 PostgreSQL 连接串；未配置（env 与 hub.env 均无）时为空串，
	// 由调用方进入安装向导。不再隐式注入默认 DSN——「看起来配过实际是默认值」
	// 的歧义经显式化消除（安装向导 setup-wizard）。
	DatabaseURL string
	// DatabaseURLFromEnv 表示 GOMON_DATABASE_URL 是否由调用方显式提供
	// （env 或 hub.env）；向导据此在表单预填并提示「密码已从环境读取」。
	DatabaseURLFromEnv bool
	// HTTPAddr 是 HTTP 监听地址（承载 UI、API 与 SSE）。
	HTTPAddr string
	// AgentHTTPAddr 是 agent 互联专用监听地址（自注册 / WebSocket / 二进制下载），
	// 与 Web 管理端口分离（Zabbix trapper 语义），agent 不应访问管理面。
	AgentHTTPAddr string
	// AdminPassword 是初始管理员密码；为空则随机生成并打印到日志。
	AdminPassword string
	// BuiltinAgentName 是内置 agent 在 Agent 管理页的显示名（默认 builtin-hub）。
	// 身份按 kind='builtin' 识别，改名会同步更新既有记录，不影响设备归属。
	BuiltinAgentName string
	// SNMPTimeout 是单次 SNMP 请求超时。
	SNMPTimeoutSeconds int
	// SNMPRetries 是单轮采集内请求失败重试次数。
	SNMPRetries int
	// MaxRepetitions 是 GETBULK 每次请求的对象数上限。
	MaxRepetitions int
	// CollectConcurrency 是采集引擎同时处理的设备数上限。
	CollectConcurrency int
	// AgentRegistrationToken 是远程 agent 自注册密钥；为空禁用自注册。
	AgentRegistrationToken string
	// RetentionRawDays 是 raw 数据（samples）保留天数（全局默认，Zabbix history 语义）。
	RetentionRawDays int
	// RetentionFiveMinDays 是 5 分钟聚合数据保留天数。
	RetentionFiveMinDays int
	// RetentionOneHourDays 是 1 小时聚合数据保留天数（Zabbix trends 语义）。
	RetentionOneHourDays int
	// RetentionCompressionDays 是 raw 压缩起始天数（超过后 chunk 列存压缩）。
	RetentionCompressionDays int
	// LogRetentionDays 是操作日志与 agent 事件日志的保留天数。
	LogRetentionDays int
	// DiscoveryProbeTimeoutMS 是网段发现时单个 IP 的 SNMP 探测超时（全局默认值，
	// 创建任务时可按任务覆盖）。
	DiscoveryProbeTimeoutMS int
	// HostMonitor 开启内置 agent 的主机自监控（Beszel 式：采集 hub 所在机器的
	// CPU/内存/磁盘/网络等系统指标，自动建 host 设备）。GOMON_HOST_MONITOR，默认开。
	HostMonitor bool
	// HostMonitorIntervalSec 是主机采集间隔（秒）。GOMON_HOST_MONITOR_INTERVAL，默认 15。
	HostMonitorIntervalSec int
	// LLDPIntervalSec 是 LLDP 邻居轮询间隔（秒，0 = 禁用）。GOMON_LLDP_INTERVAL，默认 300。
	LLDPIntervalSec int
	// HostMonitorNetAllow 是主机网卡吞吐白名单正则（设置后仅匹配网卡上报）。
	// GOMON_HOST_MONITOR_NET_ALLOW，空 = 默认黑名单（回环/容器/隧道等）。
	HostMonitorNetAllow string
	// HostMonitorDocker 是内置 agent 容器监控用的 Docker Engine API 入口
	// （Beszel Docker 集成同款指标）。GOMON_HOST_MONITOR_DOCKER：
	// 空 = 默认 unix:///var/run/docker.sock；"-"/"off" 显式关闭；也接受
	// tcp://host:port 与 http(s)://。需在 compose 里挂载 docker.sock。
	HostMonitorDocker string
	// AlertNotifyWorkers 是告警通知发送 worker 数（G-4：发送收敛为固定池，
	// 防止大规模告警时无界 goroutine）。GOMON_ALERT_NOTIFY_WORKERS，默认 16。
	AlertNotifyWorkers int
	// AlertGroupThreshold 是风暴聚合阈值：单轮单渠道 problem 通知达到该条数
	// 合并为一条摘要（F-4）。GOMON_ALERT_GROUP_THRESHOLD，默认 3，0=禁用聚合。
	AlertGroupThreshold int
	// AlertFlapWindowSec 是抖动抑制窗口（秒）：resolved 后该时长内再次 firing
	// 不发通知（F-4）。GOMON_ALERT_FLAP_WINDOW，默认 300，0=禁用。
	AlertFlapWindowSec int
}

// LoadFromEnv 从环境变量读取配置，未设置的字段使用默认值。
func LoadFromEnv() (HubConfig, error) {
	cfg := HubConfig{
		DatabaseURL:              os.Getenv("GOMON_DATABASE_URL"),
		DatabaseURLFromEnv:       os.Getenv("GOMON_DATABASE_URL") != "",
		AgentRegistrationToken:   os.Getenv("GOMON_AGENT_REGISTRATION_TOKEN"),
		HostMonitor:              envOrDefault("GOMON_HOST_MONITOR", "1") == "1",
		HostMonitorIntervalSec:   envIntOrDefault("GOMON_HOST_MONITOR_INTERVAL", 15),
		LLDPIntervalSec:          envIntOrDefault("GOMON_LLDP_INTERVAL", 300),
		AlertNotifyWorkers:       envIntOrDefault("GOMON_ALERT_NOTIFY_WORKERS", 16),
		AlertGroupThreshold:      envIntOrDefault("GOMON_ALERT_GROUP_THRESHOLD", 3),
		AlertFlapWindowSec:       envIntOrDefault("GOMON_ALERT_FLAP_WINDOW", 300),
		HostMonitorNetAllow:      os.Getenv("GOMON_HOST_MONITOR_NET_ALLOW"),
		HostMonitorDocker:        os.Getenv("GOMON_HOST_MONITOR_DOCKER"),
		RetentionRawDays:         90,
		RetentionFiveMinDays:     180,
		RetentionOneHourDays:     365,
		RetentionCompressionDays: 7,
		LogRetentionDays:         90,
		HTTPAddr:                 envOrDefault("GOMON_HTTP_ADDR", ":8090"),
		AgentHTTPAddr:            envOrDefault("GOMON_AGENT_HTTP_ADDR", ":8091"),
		AdminPassword:            os.Getenv("GOMON_ADMIN_PASSWORD"),
		BuiltinAgentName:         envOrDefault("GOMON_BUILTIN_AGENT_NAME", "builtin-hub"),
		SNMPTimeoutSeconds:       3,
		SNMPRetries:              2,
		MaxRepetitions:           25,
		CollectConcurrency:       64,
		DiscoveryProbeTimeoutMS:  1000,
	}
	if v := os.Getenv("GOMON_SNMP_TIMEOUT_SECONDS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("invalid GOMON_SNMP_TIMEOUT_SECONDS %q: %w", v, err)
		}
		cfg.SNMPTimeoutSeconds = n
	}
	// 保留期类整型配置：与 timeout/concurrency 同风格——非法值报错而非静默
	// 回退默认（静默回退会让配置拼写错误看起来「生效」实际被丢弃，2026-11 复查 G-5）。
	for _, e := range []struct {
		env string
		dst *int
	}{
		{"GOMON_RETENTION_RAW_DAYS", &cfg.RetentionRawDays},
		{"GOMON_RETENTION_5M_DAYS", &cfg.RetentionFiveMinDays},
		{"GOMON_RETENTION_1H_DAYS", &cfg.RetentionOneHourDays},
		{"GOMON_COMPRESSION_DAYS", &cfg.RetentionCompressionDays},
		{"GOMON_LOG_RETENTION_DAYS", &cfg.LogRetentionDays},
	} {
		if v := os.Getenv(e.env); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n <= 0 {
				return cfg, fmt.Errorf("invalid %s %q: must be a positive integer", e.env, v)
			}
			*e.dst = n
		}
	}
	if v := os.Getenv("GOMON_COLLECT_CONCURRENCY"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("invalid GOMON_COLLECT_CONCURRENCY %q: %w", v, err)
		}
		cfg.CollectConcurrency = n
	}
	if v := os.Getenv("GOMON_DISCOVERY_PROBE_TIMEOUT_MS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			return cfg, fmt.Errorf("invalid GOMON_DISCOVERY_PROBE_TIMEOUT_MS %q: %w", v, err)
		}
		cfg.DiscoveryProbeTimeoutMS = n
	}
	return cfg, nil
}

func envOrDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// envIntOrDefault 读取整型环境变量，未设置或非法时回退默认值。
func envIntOrDefault(key string, fallback int) int {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

// EnvFilePath 返回 hub.env 配置文件的路径：GOMON_ENV_FILE 显式指定优先，
// 否则默认相对工作目录的 data/hub.env（安装向导的落盘位置，与数据目录同域）。
func EnvFilePath() string {
	if v := strings.TrimSpace(os.Getenv("GOMON_ENV_FILE")); v != "" {
		return v
	}
	return "data/hub.env"
}

// LoadEnvFile 读取 KEY=VALUE 格式的 env 文件并注入进程环境变量，
// 仅补充缺失项——已存在的环境变量优先（env > 文件，Zabbix 式覆盖语义）。
// 文件不存在时静默返回 nil（首次启动属正常态）。
// 行内支持：export 前缀、# 注释、单双引号包裹值、空白容忍；非法行报错。
func LoadEnvFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("config: read env file %s: %w", path, err)
	}
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "export "))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("config: env file %s line %d: expected KEY=VALUE, got %q", path, i+1, line)
		}
		key = strings.TrimSpace(key)
		value = strings.TrimSpace(value)
		if key == "" {
			return fmt.Errorf("config: env file %s line %d: empty key", path, i+1)
		}
		value = unquote(value)
		// 已存在的非空环境变量优先（不动），保证 env > hub.env；
		// 空串与未设置等价（项目 envOrDefault 同语义），允许文件补充。
		if os.Getenv(key) == "" {
			if err := os.Setenv(key, value); err != nil {
				return fmt.Errorf("config: set %s from env file: %w", key, err)
			}
		}
	}
	return nil
}

// unquote 去除值两侧成对的单/双引号（不成对则原样返回）。
func unquote(v string) string {
	if len(v) >= 2 {
		if (v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'') {
			return v[1 : len(v)-1]
		}
	}
	return v
}
