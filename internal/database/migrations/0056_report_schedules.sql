-- 报表定时发送（F-6）：report_schedules 排程表。
-- devices 为 JSONB 数组（与 POST /api/report/send 的 devices 字段同构）：
--   [{"device_id":1,"series_keys":["..."],"series_meta":[{"key":"...","label":"...","color":"...","smooth":false}]}]
-- frequency：daily=每天 hour:minute 触发；weekly=每周 day_of_week(0=周日..6=周六) 的 hour:minute 触发。
-- last_run_at 记录最近一次触发（含手动立即执行），调度器按「锚点已过且 last_run_at 早于锚点」判定，
-- 重启/宕机恢复后不重发；触发前先写 last_run_at 防止发送耗时跨分钟导致的重入。
CREATE TABLE IF NOT EXISTS report_schedules (
    id             BIGSERIAL PRIMARY KEY,
    name           TEXT NOT NULL,
    window_seconds BIGINT NOT NULL DEFAULT 86400,
    devices        JSONB NOT NULL DEFAULT '[]',
    channel_ids    BIGINT[] NOT NULL DEFAULT '{}',
    note           TEXT NOT NULL DEFAULT '',
    frequency      TEXT NOT NULL DEFAULT 'daily',
    day_of_week    INT NOT NULL DEFAULT 1,
    hour           INT NOT NULL DEFAULT 8,
    minute         INT NOT NULL DEFAULT 0,
    enabled        BOOLEAN NOT NULL DEFAULT TRUE,
    last_run_at    TIMESTAMPTZ,
    last_ok        BOOLEAN,
    created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
