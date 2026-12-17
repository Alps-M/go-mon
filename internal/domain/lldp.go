package domain

// LLDPNeighbor 是 LLDP 邻居表（LLDP-MIB lldpRemTable）中的一条发现记录，
// 描述「本设备某端口上看到的对端设备」。字段已格式化为人类可读字符串
// （MAC 十六进制冒号、网络地址点分等）。agent 周期轮询后整体上报，
// hub 以快照语义存入 device_neighbors 表，供拓扑图一键生成连线（整改 F-3）。
type LLDPNeighbor struct {
	LocalPort     string `json:"local_port"`      // 本地端口标识（lldpLocPortId）
	LocalPortDesc string `json:"local_port_desc"` // 本地端口描述（lldpLocPortDesc）
	ChassisID     string `json:"chassis_id"`      // 对端 chassis id（MAC/IP/名称）
	PortID        string `json:"port_id"`         // 对端端口标识
	PortDesc      string `json:"port_desc"`       // 对端端口描述
	SysName       string `json:"sys_name"`        // 对端系统名
	SysDesc       string `json:"sys_desc"`        // 对端系统描述
	MgmtAddr      string `json:"mgmt_addr"`       // 对端管理地址（lldpRemManAddr，尽力解析）
}
