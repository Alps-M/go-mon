-- 0028: 主机监控（Beszel 式）——agent 自身所在机器的操作系统指标采集。
-- host 设备是 agent 的“自监控设备”：无 SNMP 采集（不需要模板），
-- series 全部来自 agent 内部 hostmon 采集器（d{id}/host*/*）。
ALTER TABLE devices ADD COLUMN kind text NOT NULL DEFAULT 'snmp';
COMMENT ON COLUMN devices.kind IS '设备种类：snmp = SNMP 采集目标；host = agent 主机自监控设备';

-- 每台 agent 至多一台 host 设备（内置 agent 同理，agent_id 指向自身 agent 记录）。
CREATE UNIQUE INDEX devices_host_agent_uniq_idx ON devices (agent_id) WHERE kind = 'host';
