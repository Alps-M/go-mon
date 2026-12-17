package server

// buildExternalGraph / collectExternalNodes 单测：未纳管 LLDP 邻居的拓扑呈现与入图。
//
// 语义（「LLDP 连线」成为未纳管邻居进图唯一入口后）：
//   - buildExternalGraph：只为已落库的 external 元素（identity_key 命中）呈现节点
//     并动态生成 dashed 虚线；未落库的邻居不上图；
//   - collectExternalNodes：「LLDP 连线」时把未落库的未纳管邻居计算为待新增元素
//     （父节点右侧列式展开定位）。
import (
	"fmt"
	"testing"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
)

func extTestNode(id, devID int64, x, y int) storage.TopoGraphDevice {
	return storage.TopoGraphDevice{ID: id, DeviceID: devID, NodeType: "device", X: float64(x), Y: float64(y)}
}

func TestBuildExternalGraph_PersistedHit(t *testing.T) {
	// 已落库的 external 元素（identity_key 命中）→ 复用正 ID/坐标/标签 + dashed 连线；
	// 未落库的邻居不上图（新语义：由「LLDP 连线」统一添加）
	gnodes := []storage.TopoGraphDevice{extTestNode(11, 101, 400, 400)}
	neighbors := map[int64][]domain.LLDPNeighbor{
		101: {{MgmtAddr: "10.0.0.9", SysName: "fw-core"}, {SysName: "ext-sw-1"}},
	}
	persisted := []storage.TopoNode{
		{ID: 77, MapID: 1, NodeType: "external", X: 900, Y: 700, Label: "边界防火墙", IdentityKey: "host:10.0.0.9"},
	}
	ext := buildExternalGraph(gnodes, neighbors, map[string]int64{}, map[string]int64{},
		map[int64]bool{101: true}, persisted)

	if len(ext.Nodes) != 1 || len(ext.Links) != 1 {
		t.Fatalf("want 1 node 1 link (unpersisted neighbor not shown), got %d nodes %d links", len(ext.Nodes), len(ext.Links))
	}
	// 命中落库：正 ID 77、保存坐标与自定义标签、Host 取邻居 mgmt、identity_key 回传
	n, l := ext.Nodes[0], ext.Links[0]
	if n.ID != 77 || n.NodeType != "external" || n.DeviceID != 0 || n.X != 900 || n.Y != 700 || n.Label != "边界防火墙" {
		t.Fatalf("persisted node wrong: %+v", n)
	}
	if n.IdentityKey != "host:10.0.0.9" || n.Host != "10.0.0.9" || n.Name != "fw-core" {
		t.Fatalf("persisted identity/host wrong: %+v", n)
	}
	// 虚线连线指向落库元素正 ID（父设备 → 元素）
	if l.ID != -1 || l.NodeA != 11 || l.NodeB != 77 || l.DevA != 101 || l.DevB != 0 || l.Style != "dashed" {
		t.Fatalf("persisted link wrong: %+v", l)
	}

	// 落库元素身份键为空（异常数据）→ 不命中，图上无呈现
	empty := buildExternalGraph(gnodes, neighbors, map[string]int64{}, map[string]int64{},
		map[int64]bool{101: true}, []storage.TopoNode{{ID: 78, NodeType: "external", X: 1, Y: 1}})
	if len(empty.Nodes) != 0 || len(empty.Links) != 0 {
		t.Fatalf("empty identity key should not match: %+v", empty.Nodes)
	}
}

func TestBuildExternalGraph_ManagedPeerSkipped(t *testing.T) {
	// 对端命中可见设备 / 父设备自身 → 不生成；对端是系统内设备但不可见 →
	// 同样不是"未纳管"，未落库即不上图
	gnodes := []storage.TopoGraphDevice{extTestNode(11, 101, 500, 300)}
	neighbors := map[int64][]domain.LLDPNeighbor{
		101: {
			{MgmtAddr: "10.0.0.2"},     // 命中可见设备 102
			{MgmtAddr: "10.0.0.1"},     // 命中父设备自身（自环）→ 跳过
			{ChassisID: "unknown-box"}, // 完全未纳管但未落库 → 不上图
		},
	}
	byHost := map[string]int64{"10.0.0.2": 102, "10.0.0.1": 101}
	ext := buildExternalGraph(gnodes, neighbors, byHost, map[string]int64{},
		map[int64]bool{101: true, 102: true}, nil)

	if len(ext.Nodes) != 0 || len(ext.Links) != 0 {
		t.Fatalf("managed peers and unpersisted neighbors should be skipped, got %d nodes %d links", len(ext.Nodes), len(ext.Links))
	}
}

func TestBuildExternalGraph_DedupAcrossParents(t *testing.T) {
	// 双上联同对端（已落库）→ 节点去重一次，两条虚线（每个父节点一条）
	gnodes := []storage.TopoGraphDevice{extTestNode(11, 101, 400, 300), extTestNode(12, 102, 800, 300)}
	neighbors := map[int64][]domain.LLDPNeighbor{
		101: {{MgmtAddr: "10.9.9.9", SysName: "wan-gw"}},
		102: {{MgmtAddr: "10.9.9.9", SysName: "wan-gw"}},
	}
	persisted := []storage.TopoNode{
		{ID: 77, NodeType: "external", X: 600, Y: 100, IdentityKey: "host:10.9.9.9"},
	}
	ext := buildExternalGraph(gnodes, neighbors, map[string]int64{}, map[string]int64{},
		map[int64]bool{101: true, 102: true}, persisted)

	if len(ext.Nodes) != 1 {
		t.Fatalf("want 1 deduped node, got %d", len(ext.Nodes))
	}
	if len(ext.Links) != 2 {
		t.Fatalf("want 2 links (one per parent), got %d", len(ext.Links))
	}
	if ext.Nodes[0].ID != 77 || ext.Nodes[0].X != 600 || ext.Nodes[0].Y != 100 {
		t.Fatalf("persisted pos wrong: %+v", ext.Nodes[0])
	}
	if ext.Links[0].ID != -1 || ext.Links[1].ID != -2 {
		t.Fatalf("link ids should decrease: %+v %+v", ext.Links[0], ext.Links[1])
	}
}

func TestBuildExternalGraph_ImageNodeSkipped(t *testing.T) {
	// 图片元素无设备语义（DeviceID=0）→ 不参与邻居呈现
	gnodes := []storage.TopoGraphDevice{
		{ID: 99, DeviceID: 0, NodeType: "image", X: 100, Y: 100},
	}
	neighbors := map[int64][]domain.LLDPNeighbor{
		0: {{MgmtAddr: "10.5.5.5", SysName: "ghost"}}, // 防御性：图片元素的"邻居"
	}
	persisted := []storage.TopoNode{{ID: 80, NodeType: "external", X: 1, Y: 1, IdentityKey: "host:10.5.5.5"}}
	ext := buildExternalGraph(gnodes, neighbors, map[string]int64{}, map[string]int64{},
		map[int64]bool{}, persisted)
	if len(ext.Nodes) != 0 || len(ext.Links) != 0 {
		t.Fatalf("image nodes should not participate, got %d nodes %d links", len(ext.Nodes), len(ext.Links))
	}
}

func TestCollectExternalNodes_BasicAndDedup(t *testing.T) {
	// 未落库的未纳管邻居 → 待新增元素（identity_key + 显示名 + 父节点右侧偏移落位）；
	// 对端是系统内设备 / 已有同键元素 / 无法标识 → 跳过；跨设备同键只认领一次
	nodeByDev := map[int64]storage.TopoNode{
		101: {ID: 11, DeviceID: 101, X: 400, Y: 400},
		102: {ID: 12, DeviceID: 102, X: 800, Y: 400},
	}
	neighbors := map[int64][]domain.LLDPNeighbor{
		101: {
			{MgmtAddr: "10.0.0.9", SysName: "fw-core"},   // → 新元素（host 键）
			{MgmtAddr: "10.0.0.2"},                       // 命中设备 102 → 跳过
			{SysName: "", ChassisID: ""},                 // 无法标识 → 跳过
			{MgmtAddr: "10.9.9.9", SysName: "wan-gw"},    // 双上联共享对端
		},
		102: {
			{MgmtAddr: "10.9.9.9", SysName: "wan-gw"}, // 已被 101 认领 → 跳过
			{SysName: "ac-2f"},                        // → 新元素（name 键）
		},
	}
	byHost := map[string]int64{"10.0.0.2": 102}
	byName := map[string]int64{"102": 999}
	out := collectExternalNodes(nodeByDev, neighbors, byHost, byName,
		map[string]bool{"name:ac-1": true}, 1600, 900)

	if len(out) != 3 {
		t.Fatalf("want 3 new elements, got %d: %+v", len(out), out)
	}
	// 设备 ID 升序处理：101 的 fw-core 先落位（父节点(400,400) 偏移 (+150,-100)）
	if out[0].IdentityKey != "host:10.0.0.9" || out[0].Label != "fw-core" || out[0].NodeType != "external" {
		t.Fatalf("first element wrong: %+v", out[0])
	}
	if out[0].X != 550 || out[0].Y != 300 {
		t.Fatalf("first element pos wrong: %.0f,%.0f", out[0].X, out[0].Y)
	}
	// 101 的 wan-gw（k=1，行距 +130）；102 再报 wan-gw 已被认领 → 跳过
	if out[1].IdentityKey != "host:10.9.9.9" || out[1].X != 550 || out[1].Y != 430 {
		t.Fatalf("second element wrong: %.0f,%.0f %s", out[1].X, out[1].Y, out[1].IdentityKey)
	}
	// 102 的 ac-2f 用自身父节点坐标（k=0）
	if out[2].IdentityKey != "name:ac-2f" || out[2].X != 950 || out[2].Y != 300 {
		t.Fatalf("third element wrong: %.0f,%.0f %s", out[2].X, out[2].Y, out[2].IdentityKey)
	}
}

func TestCollectExternalNodes_ColumnWrapAndClamp(t *testing.T) {
	// 7 个未纳管邻居：第 7 个（k=6）换列（列距 +160），行号回绕到顶；
	// 父节点靠画布右下角 → 越界钳制
	nodeByDev := map[int64]storage.TopoNode{101: {ID: 11, DeviceID: 101, X: 1550, Y: 850}}
	ns := make([]domain.LLDPNeighbor, 0, 7)
	for i := range 7 {
		ns = append(ns, domain.LLDPNeighbor{SysName: fmt.Sprintf("ext-sw-%02d", i)})
	}
	out := collectExternalNodes(nodeByDev, map[int64][]domain.LLDPNeighbor{101: ns},
		map[string]int64{}, map[string]int64{}, nil, 1600, 900)

	if len(out) != 7 {
		t.Fatalf("want 7 elements, got %d", len(out))
	}
	// 第 1 个：x = min(1550+150, 1600-60) = 1540，y = min(850-100, 810) = 750
	if out[0].X != 1540 || out[0].Y != 750 {
		t.Fatalf("first element pos wrong: %.0f,%.0f", out[0].X, out[0].Y)
	}
	// 第 2 个 y = 850-100+130=880 → 钳到 810
	if out[1].Y != 810 {
		t.Fatalf("second element y wrong: %.0f", out[1].Y)
	}
	// 第 7 个（k=6，换列）：x = min(1550+150+160, 1540) = 1540（x 也钳满），y 回绕 750
	if out[6].X != 1540 || out[6].Y != 750 {
		t.Fatalf("7th element (column wrap) pos wrong: %.0f,%.0f", out[6].X, out[6].Y)
	}
}
