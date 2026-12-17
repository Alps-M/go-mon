-- 0029: 主机监控模板化 + agent 页面配置（每 agent 的主机采集开关）。
--
-- 1) templates.kind：模板种类（'' = SNMP 网络设备模板；'host' = 主机自监控模板）。
--    主机触发器定义在内置 host-monitor 模板（replacement of hostmon 卡片模板），
--    与 SNMP 模板触发器共用同一套规则/引擎/通知链路，但互相隔离：
--    kind 隔离保证 SNMP 设备不会误挂主机模板，主机设备不挂 SNMP 模板。
ALTER TABLE templates ADD COLUMN IF NOT EXISTS kind text NOT NULL DEFAULT '';
COMMENT ON COLUMN templates.kind IS '模板种类：空 = SNMP 网络设备模板；host = 主机自监控模板';
CREATE INDEX IF NOT EXISTS templates_kind_idx ON templates (kind);

-- 2) agents.host_monitor / host_interval_sec：agent 页面可编辑的每-agent 开关。
--    默认 true 对齐既有行为（hello 携带 hostname 即建 host 设备）；
--    host_interval_sec = 0 表示沿用全局默认间隔（SNMPMON_HOST_MONITOR_INTERVAL 或 15s）。
ALTER TABLE agents ADD COLUMN IF NOT EXISTS host_monitor boolean NOT NULL DEFAULT true;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS host_interval_sec int NOT NULL DEFAULT 0;
COMMENT ON COLUMN agents.host_monitor IS '主机自监控开关（agent 页面“编辑”表单可改）';
COMMENT ON COLUMN agents.host_interval_sec IS '主机采集间隔（秒，0 = 全局默认）';

-- 3) 迁移旧形态：内置主机卡片模板由内置 host-monitor 采集模板替代
--    （卡片与触发器定义统一进模板 YAML）。清空引用后删除卡片模板记录；
--    host 设备的模板补绑由 EnsureHostDevice 于启动/重连时幂等完成。
UPDATE devices SET card_template_id = NULL
WHERE card_template_id IN (
    SELECT id FROM card_templates WHERE name = '主机监控（内置）'
);
DELETE FROM card_templates WHERE name = '主机监控（内置）';
