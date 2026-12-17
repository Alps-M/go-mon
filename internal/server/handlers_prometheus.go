package server

import (
	"crypto/subtle"
	"fmt"
	"net/http"
	"runtime"
	"strings"

	"go-mon/internal/domain"
)

// Prometheus /metrics 导出端点（整改 F-9）：无 /api 前缀、独立于会话体系，
// 以 Bearer 令牌鉴权（GOMON_METRICS_TOKEN，未配置时端点整体 404）。
// 暴露设备状态计数、活跃告警按严重级别、agent 在线数与 Go 运行时指标，
// 文本格式手写输出（Prometheus text format 0.0.4 兼容），不引第三方依赖。

// metricsAuth 校验 Bearer 令牌（常量时间比对，防时序侧信道）。
func metricsAuth(r *http.Request, token string) bool {
	const prefix = "Bearer "
	v := r.Header.Get("Authorization")
	if !strings.HasPrefix(v, prefix) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(v[len(prefix):]), []byte(token)) == 1
}

// knownDeviceStatuses / knownSeverities 是指标标签的固定枚举（零值也输出，
// 保证 PromQL 的 rate/range 查询在无告警/全部可用时仍有序列可取）。
// 状态/级别列均由代码枚举管理（入库前有校验），不存在枚举外取值。
var knownDeviceStatuses = []domain.DeviceStatus{
	domain.DeviceAvailable, domain.DeviceUnreachable, domain.DeviceUnknown,
}

var knownSeverities = []string{
	string(domain.AlertSeverityInfo), string(domain.AlertSeverityWarning),
	string(domain.AlertSeverityAverage), string(domain.AlertSeverityHigh),
	string(domain.AlertSeverityCritical), "unknown",
}

// renderPromMetrics 组装 Prometheus 文本格式（纯函数，便于单测）。
// 计数映射中缺失的枚举值按 0 输出。
func renderPromMetrics(devByStatus map[domain.DeviceStatus]int, alertBySev map[string]int,
	agentsTotal, agentsOnline, goroutines int, heapAlloc, sysBytes uint64) string {
	var b strings.Builder

	b.WriteString("# HELP go_mon_devices_total Devices by availability status.\n")
	b.WriteString("# TYPE go_mon_devices_total gauge\n")
	for _, st := range knownDeviceStatuses {
		fmt.Fprintf(&b, "go_mon_devices_total{status=%q} %d\n", st, devByStatus[st])
	}

	b.WriteString("# HELP go_mon_alerts_active_total Active alert events (pending/firing) by severity.\n")
	b.WriteString("# TYPE go_mon_alerts_active_total gauge\n")
	for _, sev := range knownSeverities {
		fmt.Fprintf(&b, "go_mon_alerts_active_total{severity=%q} %d\n", sev, alertBySev[sev])
	}

	fmt.Fprintf(&b, "# HELP go_mon_agents_total Total registered agents.\n"+
		"# TYPE go_mon_agents_total gauge\n"+
		"go_mon_agents_total %d\n", agentsTotal)
	fmt.Fprintf(&b, "# HELP go_mon_agents_online_total Agents with an established connection.\n"+
		"# TYPE go_mon_agents_online_total gauge\n"+
		"go_mon_agents_online_total %d\n", agentsOnline)

	fmt.Fprintf(&b, "# HELP go_goroutines Number of goroutines that currently exist.\n"+
		"# TYPE go_goroutines gauge\n"+
		"go_goroutines %d\n", goroutines)
	fmt.Fprintf(&b, "# HELP go_memstats_alloc_bytes Number of bytes allocated in heap and currently in use.\n"+
		"# TYPE go_memstats_alloc_bytes gauge\n"+
		"go_memstats_alloc_bytes %d\n", heapAlloc)
	fmt.Fprintf(&b, "# HELP go_memstats_sys_bytes Number of bytes obtained from system.\n"+
		"# TYPE go_memstats_sys_bytes gauge\n"+
		"go_memstats_sys_bytes %d\n", sysBytes)
	return b.String()
}

// handlePromMetrics 服务 /metrics（令牌未配置时 404，视同端点不存在）。
func (s *Server) handlePromMetrics(w http.ResponseWriter, r *http.Request) {
	if s.metricsToken == "" {
		writeError(w, http.StatusNotFound, "not found")
		return
	}
	if !metricsAuth(r, s.metricsToken) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="go-mon"`)
		writeError(w, http.StatusUnauthorized, "invalid bearer token")
		return
	}
	ctx := r.Context()
	devByStatus, err := s.store.CountDevicesByStatus(ctx)
	if err != nil {
		s.logger.Warn("prometheus: collect metrics failed", "err", err)
		writeError(w, http.StatusInternalServerError, "collect metrics failed")
		return
	}
	alertBySev, err := s.store.CountActiveAlertsBySeverity(ctx)
	if err != nil {
		s.logger.Warn("prometheus: collect metrics failed", "err", err)
		writeError(w, http.StatusInternalServerError, "collect metrics failed")
		return
	}
	agentByStatus, err := s.store.CountAgentsByStatus(ctx)
	if err != nil {
		s.logger.Warn("prometheus: collect metrics failed", "err", err)
		writeError(w, http.StatusInternalServerError, "collect metrics failed")
		return
	}
	agentsTotal, agentsOnline := 0, 0
	for st, n := range agentByStatus {
		agentsTotal += n
		if st == "online" {
			agentsOnline = n
		}
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	body := renderPromMetrics(devByStatus, alertBySev, agentsTotal, agentsOnline,
		runtime.NumGoroutine(), ms.HeapAlloc, ms.Sys)
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	_, _ = w.Write([]byte(body))
}
