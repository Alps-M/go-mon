-- 0058: 设备级「LLDP 邻居采集」开关（devices.lldp_enabled）。
-- 与全局开关（settings.lldp_polling_enabled，缺省开）两级联动：
-- 生效 = 全局开 && 设备开。agent 计划携带该字段跳过探测；
-- ingest 对全局关闭时的邻居上报兜底丢弃（覆盖远程 agent 路径）。
-- 历史设备默认开启，保持既有采集行为不变。
ALTER TABLE devices ADD COLUMN lldp_enabled boolean NOT NULL DEFAULT true;
