package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go-mon/internal/domain"
)

// TestMetricsAuth 校验 Bearer 令牌比对（含常量时间比对的入口语义）。
func TestMetricsAuth(t *testing.T) {
	const token = "s3cret-token"
	cases := []struct {
		name string
		hdr  string
		want bool
	}{
		{"缺失 Authorization 头", "", false},
		{"非 Bearer 方案", "Basic s3cret-token", false},
		{"Bearer 前缀但令牌错误", "Bearer wrong-token", false},
		{"Bearer 前缀大小写敏感", "bearer s3cret-token", false},
		{"正确令牌", "Bearer " + token, true},
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if c.hdr != "" {
			r.Header.Set("Authorization", c.hdr)
		}
		if got := metricsAuth(r, token); got != c.want {
			t.Errorf("%s: metricsAuth = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestHandlePromMetricsAuthGates 校验令牌门控：未配置 404、无/错令牌 401
//（均在触达存储之前返回，Server 无需装配依赖）。
func TestHandlePromMetricsAuthGates(t *testing.T) {
	cases := []struct {
		name   string
		token  string
		hdr    string
		expect int
	}{
		{"令牌未配置整体 404", "", "", http.StatusNotFound},
		{"已配置但无令牌 401", "t", "", http.StatusUnauthorized},
		{"已配置但令牌错误 401", "t", "Bearer bad", http.StatusUnauthorized},
	}
	for _, c := range cases {
		s := &Server{metricsToken: c.token}
		r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if c.hdr != "" {
			r.Header.Set("Authorization", c.hdr)
		}
		w := httptest.NewRecorder()
		s.handlePromMetrics(w, r)
		if w.Code != c.expect {
			t.Errorf("%s: status = %d, want %d", c.name, w.Code, c.expect)
		}
	}
}

// TestRenderPromMetrics 校验文本格式输出：已知枚举零值补齐、计数正确、
// agent 与 Go 运行时序列齐备。
func TestRenderPromMetrics(t *testing.T) {
	dev := map[domain.DeviceStatus]int{
		domain.DeviceAvailable:   3,
		domain.DeviceUnreachable: 1,
	}
	alerts := map[string]int{
		string(domain.AlertSeverityWarning): 2,
		"unknown":                           1,
	}
	out := renderPromMetrics(dev, alerts, 4, 2, 42, 1024, 8192)

	checks := []string{
		// 设备状态：未出现的 unknown 按零值补齐
		`go_mon_devices_total{status="available"} 3`,
		`go_mon_devices_total{status="unreachable"} 1`,
		`go_mon_devices_total{status="unknown"} 0`,
		// 告警级别：warning=2 / unknown=1 / 其余零值补齐
		`go_mon_alerts_active_total{severity="warning"} 2`,
		`go_mon_alerts_active_total{severity="unknown"} 1`,
		`go_mon_alerts_active_total{severity="info"} 0`,
		`go_mon_alerts_active_total{severity="critical"} 0`,
		// agent 与运行时
		"go_mon_agents_total 4",
		"go_mon_agents_online_total 2",
		"go_goroutines 42",
		"go_memstats_alloc_bytes 1024",
		"go_memstats_sys_bytes 8192",
	}
	for _, want := range checks {
		if !strings.Contains(out, want+"\n") {
			t.Errorf("metrics output missing %q:\n%s", want, out)
		}
	}
	// TYPE/HELP 头与序列行成对出现
	for _, m := range []string{"go_mon_devices_total", "go_mon_alerts_active_total", "go_goroutines"} {
		if !strings.Contains(out, "# TYPE "+m+" gauge\n") || !strings.Contains(out, "# HELP "+m) {
			t.Errorf("metrics output missing HELP/TYPE for %s", m)
		}
	}
}
