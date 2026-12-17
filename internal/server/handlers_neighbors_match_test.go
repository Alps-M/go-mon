package server

import (
	"testing"

	"go-mon/internal/domain"
)

// TestPeerDeviceIndexes 覆盖对端匹配索引构建：host/name 空值不入索引、同名后写覆盖。
func TestPeerDeviceIndexes(t *testing.T) {
	devices := []domain.Device{
		{ID: 1, Host: "10.0.0.1", Name: "core-sw"},
		{ID: 2, Host: "10.0.0.2", Name: "gw"},
		{ID: 3, Host: "", Name: "no-host"}, // 空 host 不入 byHost
		{ID: 4, Host: "10.0.0.4", Name: ""}, // 空 name 不入 byName
	}
	byHost, byName := peerDeviceIndexes(devices)
	if byHost["10.0.0.1"] != 1 || byHost["10.0.0.2"] != 2 {
		t.Fatalf("byHost 命中失败: %v", byHost)
	}
	if _, ok := byHost[""]; ok {
		t.Fatal("空 host 不应入索引")
	}
	if byName["core-sw"] != 1 || byName["gw"] != 2 || byName["no-host"] != 3 {
		t.Fatalf("byName 命中失败: %v", byName)
	}
}

// TestMatchNeighborPeer 覆盖对端设备三级匹配：① 管理地址=host ② 系统名=设备名
// ③ 端口 ID=设备名（H3C Comware 怪癖：lldpRemPortId 位填对端 sysName）。
func TestMatchNeighborPeer(t *testing.T) {
	byHost := map[string]int64{"10.0.0.1": 1, "10.0.0.2": 2}
	byName := map[string]int64{"core-sw": 1, "gw": 2}

	cases := []struct {
		name string
		n    domain.LLDPNeighbor
		want int64
	}{
		{"管理地址优先命中", domain.LLDPNeighbor{MgmtAddr: "10.0.0.1", SysName: "gw"}, 1},
		{"系统名命中", domain.LLDPNeighbor{SysName: "core-sw"}, 1},
		{"端口ID怪癖命中", domain.LLDPNeighbor{PortID: "gw"}, 2},
		{"管理地址优先于系统名", domain.LLDPNeighbor{MgmtAddr: "10.0.0.2", SysName: "core-sw"}, 2},
		{"系统名优先于端口ID", domain.LLDPNeighbor{SysName: "gw", PortID: "core-sw"}, 2},
		{"全空未命中", domain.LLDPNeighbor{}, 0},
		{"未知标识未命中", domain.LLDPNeighbor{MgmtAddr: "1.1.1.1", SysName: "external", PortID: "other"}, 0},
	}
	for _, c := range cases {
		if got := matchNeighborPeer(byHost, byName, c.n); got != c.want {
			t.Errorf("%s: got %d, want %d", c.name, got, c.want)
		}
	}
}
