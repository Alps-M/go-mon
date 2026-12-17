-- 0016_alert_channels_actions.sql: 告警渠道与动作独立化（迭代1）。
-- 1) alert_channels: 通知渠道（webhook/钉钉/飞书/企微/邮件），独立于规则，可复用。
-- 2) alert_actions: 告警动作（条件匹配→多渠道发送→抑制/升级），对齐 Zabbix Action + Alertmanager routing。
-- 3) alert_events 加 last_notified_at/notify_count 支持重复发送抑制与升级。
-- 4) alert_rules.webhook_url 保留兼容（存量规则迁移期仍可用），新规则走动作+渠道。

CREATE TABLE alert_channels (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text              NOT NULL,
    type       text              NOT NULL,        -- webhook|dingtalk|feishu|wechat|email
    config     jsonb             NOT NULL DEFAULT '{}'::jsonb,
    enabled    boolean           NOT NULL DEFAULT true,
    created_at timestamptz       NOT NULL DEFAULT now(),
    updated_at timestamptz       NOT NULL DEFAULT now()
);

CREATE TABLE alert_actions (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name                text              NOT NULL,
    match               jsonb             NOT NULL DEFAULT '{}'::jsonb,   -- {severity,device_group,group_name}
    channel_ids         bigint[]          NOT NULL DEFAULT '{}',
    send_interval       text              NOT NULL DEFAULT '',             -- 如 30m，空=只发一次
    escalate_after      text              NOT NULL DEFAULT '',             -- 如 1h，空=不升级
    escalate_channel_ids bigint[]         NOT NULL DEFAULT '{}',
    enabled             boolean           NOT NULL DEFAULT true,
    created_at          timestamptz       NOT NULL DEFAULT now(),
    updated_at          timestamptz       NOT NULL DEFAULT now()
);

-- 告警事件扩展：通知时间/次数（支持重复抑制与升级判断）
ALTER TABLE alert_events ADD COLUMN IF NOT EXISTS last_notified_at timestamptz;
ALTER TABLE alert_events ADD COLUMN IF NOT EXISTS notify_count int NOT NULL DEFAULT 0;
