-- 告警规则与告警事件。
CREATE TABLE alert_rules (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         text              NOT NULL,
    group_name   text              NOT NULL DEFAULT '',
    symbol       text              NOT NULL,
    operator     text              NOT NULL DEFAULT 'gt',   -- gt|lt|gte|lte|eq|neq
    threshold    double precision  NOT NULL,
    for_cycles   int               NOT NULL DEFAULT 3,
    severity     text              NOT NULL DEFAULT 'warning',
    enabled      boolean           NOT NULL DEFAULT true,
    webhook_url  text              NOT NULL DEFAULT '',
    created_at   timestamptz       NOT NULL DEFAULT now(),
    updated_at   timestamptz       NOT NULL DEFAULT now()
);

CREATE TABLE alert_events (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    rule_id     bigint      NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
    device_id   bigint      NOT NULL,
    series_key  text        NOT NULL,
    state       text        NOT NULL DEFAULT 'pending', -- pending|firing|resolved
    value       double precision,
    started_at  timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    UNIQUE (rule_id, series_key)
);
