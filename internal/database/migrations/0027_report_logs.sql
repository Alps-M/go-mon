-- 0027_report_logs.sql（原 0019，让出重号避免与 0019_notification_logs 同号）：
-- 报表发送记录（报表页日志展示）
CREATE TABLE IF NOT EXISTS report_logs (
    id          BIGSERIAL PRIMARY KEY,
    ts          TIMESTAMPTZ NOT NULL DEFAULT now(),
    device_id   BIGINT,
    device_name TEXT NOT NULL DEFAULT '',
    time_window TEXT NOT NULL DEFAULT '',
    graph_count INT NOT NULL DEFAULT 0,
    channels    TEXT NOT NULL DEFAULT '',
    sent_count  INT NOT NULL DEFAULT 0,
    ok          BOOLEAN NOT NULL DEFAULT true,
    error       TEXT NOT NULL DEFAULT ''
);
CREATE INDEX IF NOT EXISTS idx_report_logs_ts ON report_logs (ts DESC);
