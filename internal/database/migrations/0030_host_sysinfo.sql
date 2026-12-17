-- 0030: 主机设备静态系统信息（Beszel 式系统面板数据源）。
-- agent 经 hello 携带（发行版/内核/架构/agent 版本），host 设备信息面板展示
-- （SNMP 设备不填写，仍走 SNMP 系统组字符串系列）。
ALTER TABLE devices ADD COLUMN IF NOT EXISTS sys_info jsonb;
COMMENT ON COLUMN devices.sys_info IS 'agent 上报的主机静态系统信息（host 设备专属：platform/kernel/arch/agent_version 等）';
