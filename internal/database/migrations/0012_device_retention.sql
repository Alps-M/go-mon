-- 0012_device_retention.sql: 设备级数据保留天数（对齐 Zabbix 主机级历史数据保留）
-- NULL = 使用全局默认值（SNMPMON_RETENTION_ONEHOUR_DAYS，一年粒度删除线）。

ALTER TABLE devices ADD COLUMN IF NOT EXISTS retention_days int;

-- agent 断链缓冲统计（agent 每 30 秒随 MsgStats 上报）
ALTER TABLE agents ADD COLUMN IF NOT EXISTS spool_size_kb real NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS spool_earliest_at bigint NOT NULL DEFAULT 0;
