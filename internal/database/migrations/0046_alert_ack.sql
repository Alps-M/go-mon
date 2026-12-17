-- 告警事件人工确认（Zabbix acknowledge 语义）：
-- 记录认领人/时间/备注，不改变事件状态（事件保持 firing 直到条件恢复或手动关闭）。
ALTER TABLE alert_events
    ADD COLUMN IF NOT EXISTS ack_by TEXT NOT NULL DEFAULT '',
    ADD COLUMN IF NOT EXISTS ack_at TIMESTAMPTZ,
    ADD COLUMN IF NOT EXISTS ack_note TEXT NOT NULL DEFAULT '';
