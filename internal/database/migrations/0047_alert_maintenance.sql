-- 告警静默窗口（Zabbix maintenance 简化版）：
-- 窗口期内命中对象（设备/规则）的通知被引擎抑制，事件照常记录，恢复后可回溯。
CREATE TABLE IF NOT EXISTS alert_maintenances (
    id         BIGSERIAL PRIMARY KEY,
    scope_type TEXT NOT NULL,             -- device | rule
    scope_id   BIGINT NOT NULL,
    scope_name TEXT NOT NULL DEFAULT '',  -- 冗余展示名（对象删除后仍可读）
    start_at   TIMESTAMPTZ NOT NULL,
    end_at     TIMESTAMPTZ NOT NULL,
    note       TEXT NOT NULL DEFAULT '',
    created_by TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_maint_end ON alert_maintenances (end_at);
