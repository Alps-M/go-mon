package config

// config_test.go：LoadFromEnv 纯逻辑校验（默认值 / 覆盖 / 非法整型报错，G-5 行为回归）。
// 全部用 t.Setenv 注入环境变量（用例结束自动还原），不触碰真实运行环境。
import (
	"os"
	"strings"
	"testing"
)

// allEnvKeys 是 LoadFromEnv 读取的全部环境变量名。
// 清空为空串等价于未设置（envOrDefault / os.Getenv 均以空串为未设置语义），
// 保证用例不依赖测试机的环境残留。
var allEnvKeys = []string{
	"GOMON_DATABASE_URL",
	"GOMON_HTTP_ADDR",
	"GOMON_AGENT_HTTP_ADDR",
	"GOMON_ADMIN_PASSWORD",
	"GOMON_BUILTIN_AGENT_NAME",
	"GOMON_AGENT_REGISTRATION_TOKEN",
	"GOMON_HOST_MONITOR",
	"GOMON_HOST_MONITOR_INTERVAL",
	"GOMON_HOST_MONITOR_NET_ALLOW",
	"GOMON_HOST_MONITOR_DOCKER",
	"GOMON_LLDP_INTERVAL",
	"GOMON_ALERT_NOTIFY_WORKERS",
	"GOMON_ALERT_GROUP_THRESHOLD",
	"GOMON_ALERT_FLAP_WINDOW",
	"GOMON_SNMP_TIMEOUT_SECONDS",
	"GOMON_RETENTION_RAW_DAYS",
	"GOMON_RETENTION_5M_DAYS",
	"GOMON_RETENTION_1H_DAYS",
	"GOMON_COMPRESSION_DAYS",
	"GOMON_LOG_RETENTION_DAYS",
	"GOMON_COLLECT_CONCURRENCY",
	"GOMON_DISCOVERY_PROBE_TIMEOUT_MS",
}

// clearEnv 将全部 GOMON_* 环境变量置空，隔离外部环境。
func clearEnv(t *testing.T) {
	t.Helper()
	for _, k := range allEnvKeys {
		t.Setenv(k, "")
	}
}

// TestLoadFromEnvDefaults 未设置任何环境变量时使用全部默认值。
func TestLoadFromEnvDefaults(t *testing.T) {
	clearEnv(t)
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("默认配置应加载成功，实际报错: %v", err)
	}
	if cfg.DatabaseURL != "" {
		t.Errorf("未配置时 DatabaseURL 应为空串（进安装向导），实际: %q", cfg.DatabaseURL)
	}
	if cfg.DatabaseURLFromEnv {
		t.Error("未配置时 DatabaseURLFromEnv 应为 false")
	}
	if cfg.HTTPAddr != ":8090" {
		t.Errorf("HTTPAddr 默认值不符: %q", cfg.HTTPAddr)
	}
	if cfg.AgentHTTPAddr != ":8091" {
		t.Errorf("AgentHTTPAddr 默认值不符: %q", cfg.AgentHTTPAddr)
	}
	if cfg.BuiltinAgentName != "builtin-hub" {
		t.Errorf("BuiltinAgentName 默认值不符: %q", cfg.BuiltinAgentName)
	}
	if !cfg.HostMonitor {
		t.Error("HostMonitor 默认应开启")
	}
	if cfg.HostMonitorIntervalSec != 15 {
		t.Errorf("HostMonitorIntervalSec 默认值不符: %d", cfg.HostMonitorIntervalSec)
	}
	if cfg.LLDPIntervalSec != 300 {
		t.Errorf("LLDPIntervalSec 默认值不符: %d", cfg.LLDPIntervalSec)
	}
	if cfg.AlertNotifyWorkers != 16 {
		t.Errorf("AlertNotifyWorkers 默认值不符: %d", cfg.AlertNotifyWorkers)
	}
	if cfg.AlertGroupThreshold != 3 {
		t.Errorf("AlertGroupThreshold 默认值不符: %d", cfg.AlertGroupThreshold)
	}
	if cfg.AlertFlapWindowSec != 300 {
		t.Errorf("AlertFlapWindowSec 默认值不符: %d", cfg.AlertFlapWindowSec)
	}
	if cfg.SNMPTimeoutSeconds != 3 {
		t.Errorf("SNMPTimeoutSeconds 默认值不符: %d", cfg.SNMPTimeoutSeconds)
	}
	if cfg.SNMPRetries != 2 {
		t.Errorf("SNMPRetries 默认值不符: %d", cfg.SNMPRetries)
	}
	if cfg.MaxRepetitions != 25 {
		t.Errorf("MaxRepetitions 默认值不符: %d", cfg.MaxRepetitions)
	}
	if cfg.CollectConcurrency != 64 {
		t.Errorf("CollectConcurrency 默认值不符: %d", cfg.CollectConcurrency)
	}
	if cfg.DiscoveryProbeTimeoutMS != 1000 {
		t.Errorf("DiscoveryProbeTimeoutMS 默认值不符: %d", cfg.DiscoveryProbeTimeoutMS)
	}
	if cfg.RetentionRawDays != 90 || cfg.RetentionFiveMinDays != 180 ||
		cfg.RetentionOneHourDays != 365 || cfg.RetentionCompressionDays != 7 ||
		cfg.LogRetentionDays != 90 {
		t.Errorf("保留期默认值不符: raw=%d 5m=%d 1h=%d compression=%d log=%d",
			cfg.RetentionRawDays, cfg.RetentionFiveMinDays, cfg.RetentionOneHourDays,
			cfg.RetentionCompressionDays, cfg.LogRetentionDays)
	}
}

// TestLoadFromEnvOverrides 合法环境变量覆盖各字段（表驱动）。
func TestLoadFromEnvOverrides(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		check func(HubConfig) error
	}{
		{
			name: "HTTP 地址覆盖",
			env:  map[string]string{"GOMON_HTTP_ADDR": ":9000", "GOMON_AGENT_HTTP_ADDR": ":9001"},
			check: func(c HubConfig) error {
				if c.HTTPAddr != ":9000" || c.AgentHTTPAddr != ":9001" {
					t.Errorf("地址覆盖不符: http=%q agent=%q", c.HTTPAddr, c.AgentHTTPAddr)
				}
				return nil
			},
		},
		{
			name: "主机自监控开关与间隔",
			env:  map[string]string{"GOMON_HOST_MONITOR": "0", "GOMON_HOST_MONITOR_INTERVAL": "30"},
			check: func(c HubConfig) error {
				if c.HostMonitor {
					t.Error("HOST_MONITOR=0 应关闭主机自监控")
				}
				if c.HostMonitorIntervalSec != 30 {
					t.Errorf("间隔覆盖不符: %d", c.HostMonitorIntervalSec)
				}
				return nil
			},
		},
		{
			name: "主机自监控显式开启",
			env:  map[string]string{"GOMON_HOST_MONITOR": "1"},
			check: func(c HubConfig) error {
				if !c.HostMonitor {
					t.Error("HOST_MONITOR=1 应开启主机自监控")
				}
				return nil
			},
		},
		{
			name: "LLDP 间隔置 0 合法（禁用语义）",
			env:  map[string]string{"GOMON_LLDP_INTERVAL": "0"},
			check: func(c HubConfig) error {
				if c.LLDPIntervalSec != 0 {
					t.Errorf("LLDP_INTERVAL=0 应为 0，实际 %d", c.LLDPIntervalSec)
				}
				return nil
			},
		},
		{
			name: "告警相关三项覆盖",
			env: map[string]string{
				"GOMON_ALERT_NOTIFY_WORKERS": "4",
				"GOMON_ALERT_GROUP_THRESHOLD": "10",
				"GOMON_ALERT_FLAP_WINDOW": "60",
			},
			check: func(c HubConfig) error {
				if c.AlertNotifyWorkers != 4 || c.AlertGroupThreshold != 10 || c.AlertFlapWindowSec != 60 {
					t.Errorf("告警配置覆盖不符: workers=%d threshold=%d flap=%d",
						c.AlertNotifyWorkers, c.AlertGroupThreshold, c.AlertFlapWindowSec)
				}
				return nil
			},
		},
		{
			name: "保留期整组覆盖",
			env: map[string]string{
				"GOMON_RETENTION_RAW_DAYS": "30",
				"GOMON_RETENTION_5M_DAYS":  "60",
				"GOMON_RETENTION_1H_DAYS":  "120",
				"GOMON_COMPRESSION_DAYS":   "3",
				"GOMON_LOG_RETENTION_DAYS": "14",
			},
			check: func(c HubConfig) error {
				if c.RetentionRawDays != 30 || c.RetentionFiveMinDays != 60 ||
					c.RetentionOneHourDays != 120 || c.RetentionCompressionDays != 3 ||
					c.LogRetentionDays != 14 {
					t.Errorf("保留期覆盖不符: %+v", c)
				}
				return nil
			},
		},
		{
			name: "SNMP 与采集参数覆盖",
			env: map[string]string{
				"GOMON_SNMP_TIMEOUT_SECONDS":     "10",
				"GOMON_COLLECT_CONCURRENCY":      "8",
				"GOMON_DISCOVERY_PROBE_TIMEOUT_MS": "500",
			},
			check: func(c HubConfig) error {
				if c.SNMPTimeoutSeconds != 10 || c.CollectConcurrency != 8 || c.DiscoveryProbeTimeoutMS != 500 {
					t.Errorf("SNMP/采集参数覆盖不符: timeout=%d concurrency=%d probeMS=%d",
						c.SNMPTimeoutSeconds, c.CollectConcurrency, c.DiscoveryProbeTimeoutMS)
				}
				return nil
			},
		},
		{
			name: "字符串类字段透传",
			env: map[string]string{
				"GOMON_ADMIN_PASSWORD":           "pw",
				"GOMON_BUILTIN_AGENT_NAME":       "edge-01",
				"GOMON_AGENT_REGISTRATION_TOKEN": "reg-tok",
				"GOMON_HOST_MONITOR_NET_ALLOW":   "eth0",
				"GOMON_HOST_MONITOR_DOCKER":      "tcp://127.0.0.1:2375",
				"GOMON_DATABASE_URL":             "postgres://u:p@h:5432/d",
			},
			check: func(c HubConfig) error {
				if c.AdminPassword != "pw" || c.BuiltinAgentName != "edge-01" ||
					c.AgentRegistrationToken != "reg-tok" || c.HostMonitorNetAllow != "eth0" ||
					c.HostMonitorDocker != "tcp://127.0.0.1:2375" {
					t.Errorf("字符串字段透传不符: %+v", c)
				}
				if c.DatabaseURL != "postgres://u:p@h:5432/d" || !c.DatabaseURLFromEnv {
					t.Errorf("DSN 显式配置透传不符: %q fromEnv=%v", c.DatabaseURL, c.DatabaseURLFromEnv)
				}
				return nil
			},
		},
	}
	for _, tc := range cases {
		clearEnv(t)
		for k, v := range tc.env {
			t.Setenv(k, v)
		}
		cfg, err := LoadFromEnv()
		if err != nil {
			t.Errorf("%s: 不应报错，实际: %v", tc.name, err)
			continue
		}
		if err := tc.check(cfg); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// TestLoadFromEnvInvalidIntegers 非法整型 env 启动即报错（G-5）：
// 非数字、零、负数均拒绝，错误信息包含对应 env 名便于定位。
func TestLoadFromEnvInvalidIntegers(t *testing.T) {
	keys := []string{
		"GOMON_SNMP_TIMEOUT_SECONDS",
		"GOMON_RETENTION_RAW_DAYS",
		"GOMON_RETENTION_5M_DAYS",
		"GOMON_RETENTION_1H_DAYS",
		"GOMON_COMPRESSION_DAYS",
		"GOMON_LOG_RETENTION_DAYS",
		"GOMON_COLLECT_CONCURRENCY",
		"GOMON_DISCOVERY_PROBE_TIMEOUT_MS",
	}
	badValues := []string{"abc", "0", "-1", "1.5", "1 "}
	for _, key := range keys {
		for _, bad := range badValues {
			clearEnv(t)
			t.Setenv(key, bad)
			cfg, err := LoadFromEnv()
			if err == nil {
				t.Errorf("%s=%q: 应报错，实际通过（cfg=%+v）", key, bad, cfg)
				continue
			}
			if !strings.Contains(err.Error(), key) {
				t.Errorf("%s=%q: 错误信息应包含 env 名，实际: %v", key, bad, err)
			}
		}
	}
}

// TestLoadFromEnvEmptyMeansUnset 空串等价于未设置（不报错、取默认）。
func TestLoadFromEnvEmptyMeansUnset(t *testing.T) {
	clearEnv(t)
	cfg, err := LoadFromEnv()
	if err != nil {
		t.Fatalf("空串 env 不应报错: %v", err)
	}
	if cfg.SNMPTimeoutSeconds != 3 || cfg.CollectConcurrency != 64 {
		t.Errorf("空串 env 应使用默认值: timeout=%d concurrency=%d",
			cfg.SNMPTimeoutSeconds, cfg.CollectConcurrency)
	}
}

// TestEnvIntOrDefault envIntOrDefault 纯函数语义：未设置/非法回退默认，合法取值，
// 值两侧空白容忍（TrimSpace），"0" 是合法值不回退。
func TestEnvIntOrDefault(t *testing.T) {
	cases := []struct {
		name string
		val  string
		set  bool
		want int
	}{
		{"未设置回退默认", "", false, 7},
		{"非法值回退默认", "not-a-number", true, 7},
		{"合法值生效", "42", true, 42},
		{"空白容忍", " 42 ", true, 42},
		{"零是合法值不回退", "0", true, 0},
		{"负数是合法值不回退", "-5", true, -5},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("GOMON_TEST_INT", "")
			if tc.set {
				t.Setenv("GOMON_TEST_INT", tc.val)
			}
			got := envIntOrDefault("GOMON_TEST_INT", 7)
			if got != tc.want {
				t.Errorf("envIntOrDefault(%q) = %d, 期望 %d", tc.val, got, tc.want)
			}
		})
	}
}

// TestEnvOrDefault envOrDefault 纯函数：设置即用，空回退。
func TestEnvOrDefault(t *testing.T) {
	t.Setenv("GOMON_TEST_STR", "")
	if got := envOrDefault("GOMON_TEST_STR", "fallback"); got != "fallback" {
		t.Errorf("空串应回退默认，实际 %q", got)
	}
	t.Setenv("GOMON_TEST_STR", "custom")
	if got := envOrDefault("GOMON_TEST_STR", "fallback"); got != "custom" {
		t.Errorf("设置值应生效，实际 %q", got)
	}
}

// TestLoadEnvFile hub.env 加载语义：文件补充缺失项、env 优先、注释/引号/export
// 兼容、文件不存在静默跳过、非法行报错。
func TestLoadEnvFile(t *testing.T) {
	clearEnv(t)

	// 文件不存在：静默。
	if err := LoadEnvFile(t.TempDir() + "/missing.env"); err != nil {
		t.Fatalf("文件不存在应静默，实际: %v", err)
	}

	dir := t.TempDir()
	path := dir + "/hub.env"
	content := "# 注释行\n" +
		"GOMON_DATABASE_URL=postgres://file:filepw@db-host:5432/file-db?sslmode=disable\n" +
		"export GOMON_HTTP_ADDR=\":9090\"\n" +
		"GOMON_BUILTIN_AGENT_NAME='edge-file'\n" +
		"\n" +
		"GOMON_SNMP_TIMEOUT_SECONDS=abc\n"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := LoadEnvFile(path); err != nil {
		t.Fatalf("合法文件不应报错: %v", err)
	}
	if got := os.Getenv("GOMON_DATABASE_URL"); got != "postgres://file:filepw@db-host:5432/file-db?sslmode=disable" {
		t.Errorf("DSN 注入不符: %q", got)
	}
	if got := os.Getenv("GOMON_HTTP_ADDR"); got != ":9090" {
		t.Errorf("export + 双引号解析不符: %q", got)
	}
	if got := os.Getenv("GOMON_BUILTIN_AGENT_NAME"); got != "edge-file" {
		t.Errorf("单引号解析不符: %q", got)
	}

	// env 优先：先注入再加载，文件值不得覆盖。
	clearEnv(t)
	t.Setenv("GOMON_DATABASE_URL", "postgres://env:envpw@env-host/env-db")
	if err := LoadEnvFile(path); err != nil {
		t.Fatalf("二次加载不应报错: %v", err)
	}
	if got := os.Getenv("GOMON_DATABASE_URL"); got != "postgres://env:envpw@env-host/env-db" {
		t.Errorf("env 应优先于文件，实际: %q", got)
	}

	// 非法行：报错且信息含行号。
	clearEnv(t)
	bad := dir + "/bad.env"
	if err := os.WriteFile(bad, []byte("NOT_A_KV_LINE\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := LoadEnvFile(bad)
	if err == nil || !strings.Contains(err.Error(), "line 1") {
		t.Errorf("非法行应报错并含行号，实际: %v", err)
	}
}

// TestEnvFilePath GOMON_ENV_FILE 覆盖默认路径，未设置回退 data/hub.env。
func TestEnvFilePath(t *testing.T) {
	t.Setenv("GOMON_ENV_FILE", "")
	if got := EnvFilePath(); got != "data/hub.env" {
		t.Errorf("默认路径不符: %q", got)
	}
	t.Setenv("GOMON_ENV_FILE", "/etc/go-mon/hub.env")
	if got := EnvFilePath(); got != "/etc/go-mon/hub.env" {
		t.Errorf("GOMON_ENV_FILE 覆盖不符: %q", got)
	}
}
