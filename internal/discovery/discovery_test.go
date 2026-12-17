package discovery

// discovery_test.go：仅覆盖可导出纯函数与 Discover 的取消/聚合行为。
// probeDevice 依赖真实 SNMP UDP 交互且不可注入（本任务不为注入改动生产代码），
// 并发上限的逐时刻观测因此不可行——已测「取消立即停止派发」（G-1 回归点）与
// 「仅返回 SNMPOK 设备」的聚合语义（负路径：无 SNMP 应答端时结果必为空）。
import (
	"context"
	"sync"
	"testing"
	"time"
)

// TestParseCIDR CIDR 展开为 host IP 列表：排除网络/广播地址、点对点与 /32 不跳、
// 超大网段截断、非法输入报错。
func TestParseCIDR(t *testing.T) {
	cases := []struct {
		name    string
		cidr    string
		want    []string // nil 表示只断言数量
		count   int      // 期望条目数
		wantErr bool
	}{
		{
			name:  "/24 展开为 254 个 host（去掉网络与广播地址）",
			cidr:  "192.168.1.0/24",
			count: 254,
		},
		{
			name:  "/24 首尾为 .1 与 .254",
			cidr:  "192.168.1.0/24",
			want:  nil, // 只查首尾，见下方断言
			count: 254,
		},
		{
			name:  "/30 去掉网络与广播后剩 2 个",
			cidr:  "192.168.1.4/30",
			want:  []string{"192.168.1.5", "192.168.1.6"},
			count: 2,
		},
		{
			name:  "/31 点对点不跳（2 个地址）",
			cidr:  "10.0.0.0/31",
			want:  []string{"10.0.0.0", "10.0.0.1"},
			count: 2,
		},
		{
			name:  "/32 单主机不跳",
			cidr:  "192.168.1.7/32",
			want:  []string{"192.168.1.7"},
			count: 1,
		},
		{
			name:  "超大网段截断（/21 防止展开失控，现行为 append 后 break）",
			cidr:  "10.0.0.0/21",
			count: 1025,
		},
		{
			name:    "非法 CIDR 报错",
			cidr:    "not-a-cidr",
			wantErr: true,
		},
		{
			name:    "掩码越界报错",
			cidr:    "192.168.1.0/33",
			wantErr: true,
		},
		{
			name:    "裸 IP（无掩码）报错",
			cidr:    "192.168.1.1",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ips, err := parseCIDR(tc.cidr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("parseCIDR(%q) 错误=%v，期望错误=%v", tc.cidr, err, tc.wantErr)
			}
			if tc.wantErr {
				return
			}
			if len(ips) != tc.count {
				t.Fatalf("parseCIDR(%q) 返回 %d 个 IP，期望 %d", tc.cidr, len(ips), tc.count)
			}
			if tc.want != nil {
				for i, w := range tc.want {
					if ips[i] != w {
						t.Errorf("ips[%d] = %s，期望 %s", i, ips[i], w)
					}
				}
			}
		})
	}

	// /24 的首尾与单调性单独断言
	ips, err := parseCIDR("192.168.1.0/24")
	if err != nil {
		t.Fatalf("展开 /24 失败: %v", err)
	}
	if ips[0] != "192.168.1.1" || ips[len(ips)-1] != "192.168.1.254" {
		t.Errorf("/24 首尾不符: first=%s last=%s", ips[0], ips[len(ips)-1])
	}
	for i := 1; i < len(ips); i++ {
		if ips[i] == ips[i-1] {
			t.Errorf("IP 列表出现重复: %s", ips[i])
		}
	}
}

// TestDefaultDiscoverConfig 默认发现参数。
func TestDefaultDiscoverConfig(t *testing.T) {
	cfg := DefaultDiscoverConfig()
	if cfg.Community != "public" {
		t.Errorf("默认 community 应为 public，实际 %q", cfg.Community)
	}
	if cfg.Port != 161 {
		t.Errorf("默认端口应为 161，实际 %d", cfg.Port)
	}
	if cfg.Timeout != 2*time.Second {
		t.Errorf("默认超时应为 2s，实际 %v", cfg.Timeout)
	}
	if cfg.Concurrency != 32 {
		t.Errorf("默认并发应为 32，实际 %d", cfg.Concurrency)
	}
	if cfg.TaskID != "" || cfg.CIDR != "" {
		t.Errorf("TaskID/CIDR 默认应为空: %q/%q", cfg.TaskID, cfg.CIDR)
	}
}

// TestDiscoverInvalidCIDR 非法网段返回错误且无结果。
func TestDiscoverInvalidCIDR(t *testing.T) {
	devices, err := Discover(context.Background(), DiscoverConfig{CIDR: "garbage"})
	if err == nil {
		t.Fatal("非法 CIDR 应报错")
	}
	if devices != nil {
		t.Errorf("出错时结果应为 nil，实际 %v", devices)
	}
}

// TestDiscoverPreCanceledCtx ctx 已取消时立即返回：不派发任何探测（G-1 回归——
// 派发循环必须先检查 ctx 再取信号量），进度回调零次，结果为空。
// 用 /24 大网段放大对照：若取消未生效，将派发 254 个探测并产生进度回调。
func TestDiscoverPreCanceledCtx(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // 先取消再调用

	var mu sync.Mutex
	progressCalls := 0
	cfg := DiscoverConfig{
		CIDR:        "192.168.1.0/24", // 254 个 IP
		Community:   "public",
		Port:        9, // discard 端口，本机无 SNMP 应答
		Timeout:     100 * time.Millisecond,
		Concurrency: 4,
		ProgressFn: func(scanned, total, found int, devices []DiscoveredDevice) {
			mu.Lock()
			progressCalls++
			mu.Unlock()
		},
	}

	done := make(chan struct{})
	var devices []DiscoveredDevice
	var err error
	go func() {
		defer close(done)
		devices, err = Discover(ctx, cfg)
	}()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("ctx 已取消时 Discover 应立即返回（3s 未返回说明派发未检查 ctx）")
	}
	if err != nil {
		t.Errorf("取消路径不应报错: %v", err)
	}
	if len(devices) != 0 {
		t.Errorf("取消路径结果应为空，实际 %d 台", len(devices))
	}
	mu.Lock()
	n := progressCalls
	mu.Unlock()
	if n != 0 {
		t.Errorf("取消后不应有任何探测完成回调，实际 %d 次", n)
	}
}

// TestDiscoverCancelMidRun 运行中取消：已派发探测自然退出后整体返回，
// 不得无限继续派发（回环网段 + 本机丢弃端口，探测要么快速失败要么受
// Timeout 约束；8s 守护远小于全部 254 个 IP 串行探测所需时间）。
func TestDiscoverCancelMidRun(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	gotProgress := make(chan struct{}, 1)
	var once sync.Once
	cfg := DiscoverConfig{
		CIDR:        "127.0.0.0/24", // 回环网段，端口未监听，探测快速失败
		Community:   "public",
		Port:        16161, // 本机未监听的端口
		Timeout:     150 * time.Millisecond,
		Concurrency: 4,
		ProgressFn: func(scanned, total, found int, devices []DiscoveredDevice) {
			once.Do(func() {
				gotProgress <- struct{}{}
			})
		},
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = Discover(ctx, cfg)
	}()

	select {
	case <-gotProgress:
	case <-time.After(8 * time.Second):
		t.Fatal("8s 内无任何进度回调，探测派发疑似被阻塞")
	}
	cancel() // 有探测完成即取消

	select {
	case <-done:
	case <-time.After(8 * time.Second):
		t.Fatal("取消后 Discover 未在 8s 内返回（疑似取消后仍持续派发）")
	}
}

// TestDiscoverProgressFinalCallback 全轮扫描完成时（n==total）触发最终进度回调：
// scanned/total/found 与实际一致，全部失败时结果聚合为空。
func TestDiscoverProgressFinalCallback(t *testing.T) {
	var mu sync.Mutex
	var lastScanned, lastTotal, lastFound int
	calls := 0
	cfg := DiscoverConfig{
		CIDR:        "127.0.0.0/29", // 6 个 host IP
		Community:   "public",
		Port:        16161, // 未监听端口：全部探测失败
		Timeout:     100 * time.Millisecond,
		Concurrency: 8,
		ProgressFn: func(scanned, total, found int, devices []DiscoveredDevice) {
			mu.Lock()
			defer mu.Unlock()
			calls++
			lastScanned, lastTotal, lastFound = scanned, total, found
		},
	}

	devices, err := Discover(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Discover 不应报错: %v", err)
	}
	if len(devices) != 0 {
		t.Errorf("无 SNMP 应答时聚合结果应为空，实际 %d 台", len(devices))
	}
	mu.Lock()
	defer mu.Unlock()
	if calls == 0 {
		t.Fatal("应有至少一次进度回调（n==total 时必触发）")
	}
	if lastScanned != 6 || lastTotal != 6 {
		t.Errorf("最终回调 scanned/total 应为 6/6，实际 %d/%d", lastScanned, lastTotal)
	}
	if lastFound != 0 {
		t.Errorf("最终回调 found 应为 0，实际 %d", lastFound)
	}
}
