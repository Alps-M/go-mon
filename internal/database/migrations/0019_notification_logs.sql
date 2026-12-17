-- 0019_notification_logs.sql: 通知发送日志（告警渠道发送与报表发送共用）。
-- 凡经已配置渠道发送信息的都记录到此表，日志导航页可查。
CREATE TABLE notification_logs (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    source       text        NOT NULL,        -- alert | report（告警引擎 | 报表页发送）
    channel_id   bigint,
    channel_name text        NOT NULL DEFAULT '',
    channel_type text        NOT NULL DEFAULT '',
    rule_name    text        NOT NULL DEFAULT '',   -- 告警来源时填规则名
    device_id    bigint,
    device_name  text        NOT NULL DEFAULT '',
    series_key   text        NOT NULL DEFAULT '',
    state        text        NOT NULL DEFAULT '',   -- firing | resolved | report
    ok           boolean     NOT NULL DEFAULT false,
    error        text        NOT NULL DEFAULT '',
    sent_at      timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX notification_logs_sent_at_idx ON notification_logs (sent_at DESC);
CREATE INDEX notification_logs_source_idx ON notification_logs (source);
