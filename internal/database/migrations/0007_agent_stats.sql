-- 0007_agent_stats.sql: agent 运行统计列（类似 Zabbix proxy 统计信息）
-- agent 每 30 秒上报一次，hub 写入这些列供 UI 展示。

ALTER TABLE agents ADD COLUMN IF NOT EXISTS series_count       int       NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS items_collected    bigint    NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS values_per_sec     real      NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS queue_size         int       NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS mem_alloc_mb       real      NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS goroutines         int       NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS collect_errors     bigint    NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS last_collect_at    bigint    NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS uptime_sec         bigint    NOT NULL DEFAULT 0;
ALTER TABLE agents ADD COLUMN IF NOT EXISTS stats_at           timestamptz;
