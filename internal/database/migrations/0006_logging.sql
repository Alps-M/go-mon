-- 日志系统：操作日志与 agent 事件日志。
CREATE TABLE operation_logs (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username   text        NOT NULL DEFAULT '',
    action     text        NOT NULL,              -- login|create|update|delete|test|rotate_token|...
    resource   text        NOT NULL DEFAULT '',   -- device|template|card_template|agent|alert_rule|...
    resource_id text       NOT NULL DEFAULT '',
    detail     text        NOT NULL DEFAULT '',   -- 人类可读描述
    ip         text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX operation_logs_created_idx ON operation_logs (created_at DESC);
CREATE INDEX operation_logs_action_idx ON operation_logs (action);

CREATE TABLE agent_logs (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    agent_id   bigint      NOT NULL DEFAULT 0,
    agent_name text        NOT NULL DEFAULT '',
    event      text        NOT NULL,              -- connect|disconnect|register|plan_sent|plan_applied|heartbeat_timeout|collect_error
    detail     text        NOT NULL DEFAULT '',
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX agent_logs_created_idx ON agent_logs (created_at DESC);
CREATE INDEX agent_logs_agent_idx ON agent_logs (agent_id);
