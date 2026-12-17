// Package discovery 实现网段自动发现：
// 1. ICMP ping sweep 扫描网段存活主机
// 2. 对存活主机尝试 SNMP v2c 探测（读取 sysDescr/sysObjectID）
// 3. 返回可添加的设备清单（供前端选择批量导入）
package discovery

import (
	"context"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gosnmp/gosnmp"
)

// DiscoveredDevice 是发现的一台设备。
type DiscoveredDevice struct {
	IP          string `json:"ip"`
	Reachable   bool   `json:"reachable"`
	SNMPOK      bool   `json:"snmp_ok"`
	SysName     string `json:"sys_name,omitempty"`
	SysDescr    string `json:"sys_descr,omitempty"`
	SysObjectID string `json:"sys_object_id,omitempty"`
	Error       string `json:"error,omitempty"`
}

// DiscoverConfig 是发现任务的参数。
type DiscoverConfig struct {
	TaskID      string                                                      // 任务 ID（进度上报用）
	CIDR        string                                                      // 网段，如 192.168.1.0/24
	Community   string                                                      // SNMP v2c community
	Port        int                                                         // SNMP 端口（默认 161）
	Timeout     time.Duration                                               // 单 IP 探测超时
	Concurrency int                                                         // 并发探测数
	ProgressFn  func(scanned, total, found int, devices []DiscoveredDevice) // 进度回调（含已发现设备）
}

// DefaultDiscoverConfig 返回默认配置。
func DefaultDiscoverConfig() DiscoverConfig {
	return DiscoverConfig{
		Community:   "public",
		Port:        161,
		Timeout:     2 * time.Second,
		Concurrency: 32,
	}
}

// Discover 执行网段发现：ping sweep + SNMP 探测。
// 返回全部探测到的设备（含可达和不可达的 SNMP 结果）。
func Discover(ctx context.Context, cfg DiscoverConfig) ([]DiscoveredDevice, error) {
	ips, err := parseCIDR(cfg.CIDR)
	if err != nil {
		return nil, fmt.Errorf("discovery: parse CIDR: %w", err)
	}

	if cfg.Concurrency < 1 {
		cfg.Concurrency = 32
	}
	if cfg.Timeout == 0 {
		cfg.Timeout = 2 * time.Second
	}
	if cfg.Port == 0 {
		cfg.Port = 161
	}

	sem := make(chan struct{}, cfg.Concurrency)
	results := make([]DiscoveredDevice, len(ips))
	var wg sync.WaitGroup
	var scanned atomic.Int64
	total := len(ips)

	// 派发循环：ctx 取消时立即停止派发（标签 break——裸 break 只能跳出 select，
	// 曾导致取消后剩余 IP 全部绕过信号量继续派发），已派发的探测感知 ctx 自行退出。
dispatch:
	for i, ip := range ips {
		select {
		case <-ctx.Done():
			break dispatch
		case sem <- struct{}{}:
		}
		wg.Add(1)
		go func(idx int, addr string) {
			defer wg.Done()
			defer func() { <-sem }()
			results[idx] = probeDevice(ctx, addr, cfg)
			n := scanned.Add(1)
			// 进度回调：每 5% 或每 20 台上报一次（避免过于频繁）
			if cfg.ProgressFn != nil && (n%20 == 0 || n == int64(total)) {
				var foundDevs []DiscoveredDevice
				for _, r := range results {
					if r.SNMPOK {
						foundDevs = append(foundDevs, r)
					}
				}
				cfg.ProgressFn(int(n), total, len(foundDevs), foundDevs)
			}
		}(i, ip)
	}
	wg.Wait()

	// 只返回 SNMP 探测成功的设备
	var out []DiscoveredDevice
	for _, r := range results {
		if r.SNMPOK {
			out = append(out, r)
		}
	}
	return out, nil
}

// parseCIDR 将 CIDR 展开为 host IP 列表（排除网络地址和广播地址）。
// /24 → 254 个 host（.1 ~ .254），/30 → 2 个，/31 → 2 个（点对点）。
func parseCIDR(cidr string) ([]string, error) {
	_, ipnet, err := net.ParseCIDR(cidr)
	if err != nil {
		return nil, err
	}
	ones, bits := ipnet.Mask.Size()
	hostBits := bits - ones
	var ips []string
	for ip := ipnet.IP.Mask(ipnet.Mask); ipnet.Contains(ip); incIP(ip) {
		if hostBits > 1 {
			// 跳过网络地址（第一个）和广播地址（最后一个）
			if ip.Equal(ipnet.IP.Mask(ipnet.Mask)) || isBroadcast(ip, ipnet) {
				continue
			}
		}
		ips = append(ips, ip.String())
		if len(ips) > 1024 {
			break
		}
	}
	return ips, nil
}

func incIP(ip net.IP) {
	for j := len(ip) - 1; j >= 0; j-- {
		ip[j]++
		if ip[j] > 0 {
			break
		}
	}
}

// isBroadcast 判断 IP 是否为网段的广播地址。
func isBroadcast(ip net.IP, ipnet *net.IPNet) bool {
	broadcast := make(net.IP, len(ipnet.IP))
	for i := range ipnet.IP {
		broadcast[i] = ipnet.IP[i] | ^ipnet.Mask[i]
	}
	return ip.Equal(broadcast)
}

// probeDevice 对单个 IP 做 SNMP v2c 探测，读取 sysName/sysDescr/sysObjectID。
func probeDevice(ctx context.Context, ip string, cfg DiscoverConfig) DiscoveredDevice {
	result := DiscoveredDevice{IP: ip}

	g := &gosnmp.GoSNMP{
		Target:    ip,
		Port:      uint16(cfg.Port),
		Community: cfg.Community,
		Version:   gosnmp.Version2c,
		Timeout:   cfg.Timeout,
		Retries:   1,
		Transport: "udp",
	}
	if err := g.Connect(); err != nil {
		result.Error = err.Error()
		return result
	}
	defer g.Conn.Close()

	resp, err := g.Get([]string{
		".1.3.6.1.2.1.1.5.0", // sysName
		".1.3.6.1.2.1.1.1.0", // sysDescr
		".1.3.6.1.2.1.1.2.0", // sysObjectID
	})
	if err != nil {
		result.Error = err.Error()
		return result
	}

	result.SNMPOK = true
	for _, v := range resp.Variables {
		switch v.Name {
		case ".1.3.6.1.2.1.1.5.0":
			if s, ok := v.Value.(string); ok {
				result.SysName = s
			}
		case ".1.3.6.1.2.1.1.1.0":
			if s, ok := v.Value.(string); ok {
				result.SysDescr = s
			}
		case ".1.3.6.1.2.1.1.2.0":
			if s, ok := v.Value.(string); ok {
				result.SysObjectID = s
			}
		}
	}
	return result
}
