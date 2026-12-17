package collector

import (
	"encoding/hex"
	"net"
	"strings"
	"unicode/utf8"

	"go-mon/internal/domain"
)

// LLDP-MIB（IEEE 802.1AB，.1.0.8802.1.1.2）邻居发现：遍历 lldpRemTable
// 产出结构化邻居清单，由 agent 周期轮询并整体上报 hub，供设备详情页
// 「LLDP 邻居」卡与拓扑自动连线使用（整改 F-3）。
//
// lldpRemEntry 列布局存在厂商差异：标准实现 .3 起为数据列；实测 H3C
// Comware（S5560-28F-EI-G、MSR3620，2026-11 snmpwalk 验证）整表偏移 +1
// （.3 不可访问，ChassisIdSubtype 落在 .4）。两种布局以「ChassisIdSubtype
// 列全为整数枚举」自动探测——该列是 INTEGER（1-7），内容列为 OCTET
// STRING，SNMP 类型不会混淆。
const (
	oidLldpRemManAddr  = "1.0.8802.1.1.2.1.4.2.1.2" // lldpRemManAddr（对端管理地址）
	oidLldpLocPortId   = "1.0.8802.1.1.2.1.3.7.1.3" // lldpLocPortId（本地端口表，索引 = lldpLocPortNum；.1 Num/.2 Subtype 为索引与类型列）
	oidLldpLocPortDesc = "1.0.8802.1.1.2.1.3.7.1.4" // lldpLocPortDesc
	oidIfName          = "1.3.6.1.2.1.31.1.1.1.1"   // IF-MIB ifName（索引 = ifIndex）
	oidIfAlias         = "1.3.6.1.2.1.31.1.1.1.18"  // IF-MIB ifAlias（接口描述）
)

// LldpChassisIdSubtype / LldpPortIdSubtype 枚举中 MAC 与网络地址的取值。
// 两个枚举表数值不同（chassis：mac=4、net=5；port：mac=3、net=4），
// 格式化时按各自语义传入。
const (
	lldpChassisSubMAC = 4
	lldpChassisSubNet = 5
	lldpPortSubMAC    = 3
	lldpPortSubNet    = 4
)

// lldpRemColumns 一套 lldpRemTable 数据列的 OID 布局。
type lldpRemColumns struct {
	chassisIDSubtype string // lldpRemChassisIdSubtype（INTEGER 枚举，兼作布局探测列）
	chassisID        string // lldpRemChassisId（对端标识）
	portIDSubtype    string // lldpRemPortIdSubtype（INTEGER 枚举）
	portID           string // lldpRemPortId（对端端口名）
	portDesc         string // lldpRemPortDesc（对端端口描述）
	sysName          string // lldpRemSysName（对端系统名）
	sysDesc          string // lldpRemSysDesc（对端系统描述）
}

// lldpRemLayouts lldpRemTable 列布局候选，按序探测命中。
var lldpRemLayouts = []lldpRemColumns{
	{ // 标准 IEEE 802.1AB lldpRemEntry（.1 TimeMark、.2 LocalPortNum 为索引列）
		chassisIDSubtype: "1.0.8802.1.1.2.1.4.1.1.3",
		chassisID:        "1.0.8802.1.1.2.1.4.1.1.4",
		portIDSubtype:    "1.0.8802.1.1.2.1.4.1.1.5",
		portID:           "1.0.8802.1.1.2.1.4.1.1.6",
		portDesc:         "1.0.8802.1.1.2.1.4.1.1.7",
		sysName:          "1.0.8802.1.1.2.1.4.1.1.8",
		sysDesc:          "1.0.8802.1.1.2.1.4.1.1.9",
	},
	{ // H3C Comware 实测布局：各数据列整体偏移 +1（.3 不可访问）
		chassisIDSubtype: "1.0.8802.1.1.2.1.4.1.1.4",
		chassisID:        "1.0.8802.1.1.2.1.4.1.1.5",
		portIDSubtype:    "1.0.8802.1.1.2.1.4.1.1.6",
		portID:           "1.0.8802.1.1.2.1.4.1.1.7",
		portDesc:         "1.0.8802.1.1.2.1.4.1.1.8",
		sysName:          "1.0.8802.1.1.2.1.4.1.1.9",
		sysDesc:          "1.0.8802.1.1.2.1.4.1.1.10",
	},
}

// WalkLLDPNeighbors 遍历 lldpRemTable 产出邻居清单。
// 返回错误 = 设备不支持 LLDP 或不可达（调用方不上报，保留旧快照）；
// 返回空切片 = 设备支持 LLDP 但当前无邻居（快照清空是真实语义）。
func (c *Client) WalkLLDPNeighbors() ([]domain.LLDPNeighbor, error) {
	cols, chassis, err := c.detectLldpLayout()
	if err != nil {
		return nil, err
	}
	if len(chassis) == 0 {
		return []domain.LLDPNeighbor{}, nil
	}

	// 同一行的各列共享相同索引尾串（timeMark.locPortNum.locChassisId.locPortId.remIndex），
	// 直接以 Index 字符串做行对齐键，无需解析变长段。
	chassisSub := c.walkLldpColumn(cols.chassisIDSubtype)
	portSub := c.walkLldpColumn(cols.portIDSubtype)
	portIDs := c.walkLldpColumn(cols.portID)
	portDescs := c.walkLldpColumn(cols.portDesc)
	sysNames := c.walkLldpColumn(cols.sysName)
	sysDescs := c.walkLldpColumn(cols.sysDesc)
	manAddrs := c.walkLldpColumn(oidLldpRemManAddr) // 行索引 = lldpRem 行索引 + 地址段

	// 本地端口表（索引 = 单段 lldpLocPortNum）；H3C Comware 不实现该表，
	// 行内未覆盖时回退 IF-MIB ifName/ifAlias（见 walkIFNameAlias）。回退
	// 假设 locPortNum = ifIndex（H3C 实测成立）；华为 AP 的 lldpLocPortNum
	// 是私有编号（实测 1 = GigabitEthernet0/0/0 而 ifIndex 3 才是它），且
	// 其 lldpLocPortNum 列无实例，必须以 lldpLocPortTable 优先命中。
	localPortIDs := c.walkLldpColumn(oidLldpLocPortId)
	localPortDescs := c.walkLldpColumn(oidLldpLocPortDesc)
	ifNames, ifAliases := map[string]string(nil), map[string]string(nil)

	out := make([]domain.LLDPNeighbor, 0, len(chassis))
	for _, ce := range chassis {
		idx := ce.Index // 完整索引尾串：timeMark.locPortNum.locChassisId.locPortId.remIndex
		n := domain.LLDPNeighbor{
			ChassisID: formatLldpID(lldpInt(chassisSub[idx].Value), lldpRawBytes(ce.Value), lldpChassisSubMAC, lldpChassisSubNet),
			PortID:    formatLldpID(lldpInt(portSub[idx].Value), lldpRawBytes(portIDs[idx].Value), lldpPortSubMAC, lldpPortSubNet),
			PortDesc:  strings.TrimSpace(lldpText(portDescs[idx].Value)),
			SysName:   strings.TrimSpace(lldpText(sysNames[idx].Value)),
			SysDesc:   strings.TrimSpace(lldpText(sysDescs[idx].Value)),
		}
		// 本地端口：行索引第 2 段 = lldpRemLocalPortNum（实测 H3C 等于
		// ifIndex），先查标准 lldpLocPortTable，未覆盖回退 IF-MIB
		if seg := strings.SplitN(idx, ".", 3); len(seg) >= 2 {
			pn := seg[1]
			if e, ok := localPortIDs[pn]; ok {
				n.LocalPort = strings.TrimSpace(lldpText(e.Value))
			}
			if e, ok := localPortDescs[pn]; ok {
				n.LocalPortDesc = strings.TrimSpace(lldpText(e.Value))
			}
			if n.LocalPort == "" || n.LocalPortDesc == "" {
				if ifNames == nil {
					ifNames, ifAliases = c.walkIFNameAlias()
				}
				if n.LocalPort == "" {
					n.LocalPort = ifNames[pn]
				}
				if n.LocalPortDesc == "" {
					n.LocalPortDesc = ifAliases[pn]
				}
			}
		}
		// 对端管理地址：manAddr 行索引 = 对应 lldpRem 行索引前缀 + 地址段（前缀匹配对齐）
		for mIdx, me := range manAddrs {
			if strings.HasPrefix(mIdx, idx+".") {
				if addr := parseLldpAddress(lldpRawBytes(me.Value)); addr != "" {
					n.MgmtAddr = addr
				}
				break
			}
		}
		out = append(out, n)
	}
	return out, nil
}

// detectLldpLayout 探测 lldpRemTable 列布局：按候选布局逐个 walk
// ChassisIdSubtype 列，非空且全为整数枚举即命中，并取回主列 ChassisId 行
// 数据。空结果不能命中布局——H3C Comware 对标准 .3 列返回 No Such Object
// 被 walk 吞成空切片，若凭空表误判为标准布局会导致整表列错位（2026-11-13
// 实测踩坑）。全部候选均未命中 = 设备不支持 LLDP 或当前无邻居，返回
// nil 错误由调用方按空快照处理。
func (c *Client) detectLldpLayout() (lldpRemColumns, []ColumnEntry, error) {
	for _, cols := range lldpRemLayouts {
		sub, err := c.WalkColumn(cols.chassisIDSubtype)
		if err != nil {
			continue // 列不存在（No Such Object 等）：换下一布局
		}
		if len(sub) == 0 || !allLldpEnum(sub) {
			continue // 空表或值类型不符（探到了内容列）：不是该布局
		}
		chassis, err := c.WalkColumn(cols.chassisID)
		if err != nil {
			return cols, nil, err
		}
		return cols, chassis, nil
	}
	return lldpRemColumns{}, nil, nil
}

// allLldpEnum 判断 ChassisIdSubtype 列是否全为整数枚举（LldpChassisIdSubtype
// 取值 1-7）。gosnmp 将整型值转为 float64，OCTET STRING 内容为 string，
// 据此区分 subtype 列与错位探到的内容列。
func allLldpEnum(entries []ColumnEntry) bool {
	for _, e := range entries {
		if f, ok := e.Value.(float64); !ok || f < 1 || f > 7 {
			return false
		}
	}
	return true
}

// walkIFNameAlias 取 IF-MIB ifName/ifAlias 映射（OID 尾段 = ifIndex），供
// lldpRemLocalPortNum 回退补齐本地端口名/描述。H3C Comware 不实现
// lldpLocPortTable，其 lldpRemLocalPortNum 实测与 ifIndex 一致（S5560
// 行 19131.24.1 → ifIndex 24 = GigabitEthernet1/0/24、MSR3620 行
// 24852.2.1 → ifIndex 2 = GigabitEthernet0/0）。任一列缺失返回空映射，
// 不阻塞邻居清单。
func (c *Client) walkIFNameAlias() (map[string]string, map[string]string) {
	names := make(map[string]string)
	for _, e := range c.walkLldpColumn(oidIfName) {
		if s := strings.TrimSpace(lldpText(e.Value)); s != "" {
			names[e.Index] = s
		}
	}
	alias := make(map[string]string)
	for _, e := range c.walkLldpColumn(oidIfAlias) {
		if s := strings.TrimSpace(lldpText(e.Value)); s != "" {
			alias[e.Index] = s
		}
	}
	return names, alias
}

// walkLldpColumn 宽容遍历单列：列不存在（部分设备只实现 lldpRemTable 核心
// 列）时返回空映射而非错误，不阻塞邻居清单产出。
func (c *Client) walkLldpColumn(oid string) map[string]ColumnEntry {
	entries, err := c.WalkColumn(oid)
	if err != nil {
		return map[string]ColumnEntry{}
	}
	m := make(map[string]ColumnEntry, len(entries))
	for _, e := range entries {
		m[e.Index] = e
	}
	return m
}

// lldpInt 把 SNMP 整数值（gosnmp 转 float64）转为 int。
func lldpInt(v interface{}) int {
	if f, ok := v.(float64); ok {
		return int(f)
	}
	return 0
}

// lldpRawBytes 恢复 OctetString 的原始字节（pduValue 已转 string，字节无损）。
func lldpRawBytes(v interface{}) []byte {
	if s, ok := v.(string); ok {
		return []byte(s)
	}
	return nil
}

// formatLldpID 按 LLDP 标识子类型格式化标识：macSub=macAddress（MAC 地址）、
// netSub=networkAddress（内容带 IANA 地址族前缀字节），其余子类型按可读
// 文本处理（二进制兜底转十六进制）。
func formatLldpID(subtype int, raw []byte, macSub, netSub int) string {
	if len(raw) == 0 {
		return ""
	}
	switch subtype {
	case macSub: // macAddress
		return net.HardwareAddr(raw).String()
	case netSub: // networkAddress
		return parseLldpAddress(raw)
	}
	return lldpTextOrHex(raw)
}

// parseLldpAddress 解析 LLDP LldpAddress 结构（首字节 IANA 地址族：
// 1=IPv4 2=IPv6 3=MAC）。注意部分厂商在 subtype=5 时填的是可读文本
// （接口名等），故地址族不匹配时回退按文本/十六进制处理。
func parseLldpAddress(b []byte) string {
	if len(b) < 2 {
		return ""
	}
	switch b[0] {
	case 1: // ipv4
		if len(b) == 5 {
			return net.IP(b[1:]).String()
		}
	case 2: // ipv6
		if len(b) == 17 {
			return net.IP(b[1:]).String()
		}
	case 3: // mac
		if len(b) == 7 {
			return net.HardwareAddr(b[1:]).String()
		}
	}
	return lldpTextOrHex(b)
}

// lldpText 取字符串值并过滤脏数据：部分厂商把能力位掩码等二进制值填进
// 文本列（实测单字符 "("），这类无意义单字符直接视为空。
func lldpText(v interface{}) string {
	s, ok := v.(string)
	if !ok {
		return ""
	}
	s = strings.TrimSpace(s)
	if len(s) == 1 && !isAlnumByte(s[0]) {
		return ""
	}
	return s
}

// isAlnumByte 判断字节是否为字母或数字。
func isAlnumByte(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z'
}

// lldpTextOrHex 可读文本（UTF-8 且无控制字符）直接返回，否则转小写十六进制。
func lldpTextOrHex(b []byte) string {
	if len(b) == 0 {
		return ""
	}
	if utf8.Valid(b) {
		ctl := false
		for _, c := range b {
			if c < 0x20 || c == 0x7f {
				ctl = true
				break
			}
		}
		if !ctl {
			return string(b)
		}
	}
	return strings.ToLower(hex.EncodeToString(b))
}
