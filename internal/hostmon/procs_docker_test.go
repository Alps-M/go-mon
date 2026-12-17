package hostmon

import (
	"testing"
	"time"
)

// TestAggregateProcs 验证同名 PID 聚合：CPU 差分 × 100 / 区间、内存求和、Top 截断。
func TestAggregateProcs(t *testing.T) {
	prevAt := time.Now()
	at := prevAt.Add(10 * time.Second)
	prev := map[int64]float64{1: 0.0, 2: 0.0, 3: 10.0}
	cur := map[int64]procSample{
		1: {name: "nginx", cpu: 1.0, rss: 10},    // ΔCPU 1s/10s → 10%
		2: {name: "nginx", cpu: 0.5, rss: 20},    // ΔCPU 0.5s/10s → 5%（合计 15%）
		3: {name: "worker", cpu: 30.0, rss: 999}, // 积极差异 20s → clamp 到 100%
		4: {name: "newone", cpu: 0.0, rss: 40},   // 首见 PID：本轮仅内存
	}
	rows, next := aggregateProcs(prev, prevAt, at, cur)
	if len(next) != len(cur) {
		t.Fatalf("next baseline size = %d, want %d", len(next), len(cur))
	}
	var nginx, worker, newone *procRow
	for i := range rows {
		switch rows[i].name {
		case "nginx":
			nginx = &rows[i]
		case "worker":
			worker = &rows[i]
		case "newone":
			newone = &rows[i]
		}
	}
	if nginx == nil || nginx.cpuPct != 15 || nginx.memRSS != 30 || nginx.pids != 2 {
		t.Fatalf("nginx row wrong: %+v", nginx)
	}
	if worker == nil || worker.cpuPct != 100 {
		t.Fatalf("worker row wrong: %+v", worker)
	}
	if newone == nil || newone.cpuPct != 0 || newone.memRSS != 40 || newone.pids != 1 {
		t.Fatalf("newone row wrong: %+v", newone)
	}
	if rows[0].name != "worker" || rows[1].name != "nginx" {
		t.Fatalf("top order wrong: %s, %s", rows[0].name, rows[1].name)
	}
	if procKey("a/b c") != "a%b%c" {
		t.Fatalf("procKey sanitize wrong: %q", procKey("a/b c"))
	}
}

// TestAggregateProcsLimit 验证 Top N 截断。
func TestAggregateProcsLimit(t *testing.T) {
	cur := map[int64]procSample{}
	for i := int64(0); i < TopProcessLimit+5; i++ {
		cur[i] = procSample{name: procName(i), cpu: float64(i) / 100, rss: 1}
	}
	rows, _ := aggregateProcs(map[int64]float64{int64(0): 0}, time.Now(), time.Now().Add(time.Second), cur)
	if len(rows) != TopProcessLimit {
		t.Fatalf("rows = %d, want top %d", len(rows), TopProcessLimit)
	}
}

func procName(i int64) string { // 确定性进程名
	return "proc" + string(rune('a'+i%26))
}

// TestContainerCPUAndMem 验证 Docker 计算公式（对齐 docker CLI 口径）。
func TestContainerCPUAndMem(t *testing.T) {
	var st dockerStatsRaw
	st.CPU.CPUUsage.TotalUsage = 1_200_000_000_000 // 1200 CPU-ns
	st.PreCPU.CPUUsage.TotalUsage = 1_000_000_000_000
	st.CPU.SystemCPUUsage = 20_000_000_000_000
	st.PreCPU.SystemCPUUsage = 19_000_000_000_000
	st.CPU.OnlineCPUs = 4
	// (1200-1000)/(20000-19000) × 4 × 100 = 80%
	if got := containerCPUPercent(st); got < 79.99 || got > 80.01 {
		t.Fatalf("cpu pct = %v, want 80", got)
	}
	// 内存：usage - 缓存
	st.Memory.Usage = 1000
	st.Memory.Stats = map[string]uint64{"inactive_file": 300}
	if got := containerMemUsed(st); got != 700 {
		t.Fatalf("mem used = %v, want 700", got)
	}
	// v1 cgroup: cache 键
	st.Memory.Stats = map[string]uint64{"cache": 500}
	if got := containerMemUsed(st); got != 500 {
		t.Fatalf("mem used(v1) = %v, want 500", got)
	}
	// Windows: private_working_set
	st.Memory.Stats = map[string]uint64{"private_working_set": 100}
	if got := containerMemUsed(st); got != 900 {
		t.Fatalf("mem used(win) = %v, want 900", got)
	}
}

// TestDockerDisabled 验证显式关闭判断。
func TestDockerDisabled(t *testing.T) {
	for _, s := range []string{"-", "off", "0", "none", "false", " OFF "} {
		if !dockerDisabled(s) {
			t.Fatalf("%q should be disabled", s)
		}
	}
	for _, s := range []string{"", "unix:///var/run/docker.sock", "tcp://127.0.0.1:2375"} {
		if dockerDisabled(s) {
			t.Fatalf("%q should be enabled", s)
		}
	}
}

// TestDockerKey 验证容器名实例键安全化。
func TestDockerKey(t *testing.T) {
	if got := dockerKey("/nginx-proxy"); got != "%nginx-proxy" {
		t.Fatalf("dockerKey = %q", got)
	}
	if got := dockerKey("my app:1"); got != "my%app%1" {
		t.Fatalf("dockerKey = %q", got)
	}
}
