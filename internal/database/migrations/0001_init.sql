-- snmpmon 初始 schema：用户、agent、设备、模板、实例、指标 chunk 与实时值。

CREATE TABLE users (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    username     text        NOT NULL UNIQUE,
    password_hash text       NOT NULL,
    created_at   timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE agents (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name           text        NOT NULL UNIQUE,
    kind           text        NOT NULL DEFAULT 'builtin', -- builtin | websocket | ssh
    region         text        NOT NULL DEFAULT '',
    token_hash     text        NOT NULL DEFAULT '',
    version        text        NOT NULL DEFAULT '',
    status         text        NOT NULL DEFAULT 'online',  -- online | offline | unknown
    last_heartbeat timestamptz,
    device_count   int         NOT NULL DEFAULT 0,
    created_at     timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE device_groups (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text        NOT NULL UNIQUE,
    created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE templates (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name       text        NOT NULL UNIQUE,
    yaml       text        NOT NULL,
    builtin    boolean     NOT NULL DEFAULT false,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE devices (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name         text        NOT NULL,
    host         text        NOT NULL,
    port         int         NOT NULL DEFAULT 161,
    agent_id     bigint      REFERENCES agents(id),
    group_id     bigint      REFERENCES device_groups(id),
    template_ids bigint[]    NOT NULL DEFAULT '{}',
    snmp_auth    jsonb       NOT NULL,               -- {"version":"2c","community":"enc:v1:..."}
    status       text        NOT NULL DEFAULT 'unknown', -- unknown | available | unreachable
    last_seen    timestamptz,
    last_error   text        NOT NULL DEFAULT '',
    created_at   timestamptz NOT NULL DEFAULT now(),
    updated_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX devices_agent_idx ON devices (agent_id);

-- LLD 发现并物化的实例（如接口）。last_seen 停止更新表示实例已消失。
CREATE TABLE instances (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    device_id     bigint      NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    group_name    text        NOT NULL,
    key           text        NOT NULL,
    labels        jsonb       NOT NULL DEFAULT '{}',
    discovered_at timestamptz NOT NULL DEFAULT now(),
    last_seen     timestamptz NOT NULL DEFAULT now(),
    UNIQUE (device_id, group_name, key)
);
CREATE INDEX instances_device_idx ON instances (device_id);

-- 指标时序：每 series 每小时一个 blob（delta 时间戳 + float64 + zstd）。
-- series_key 形如 d1/interfaces/ifHCInOctets/2。
CREATE TABLE samples_chunk (
    series_key text        NOT NULL,
    hour_ts    timestamptz NOT NULL,
    points     int         NOT NULL,
    blob       bytea       NOT NULL,
    PRIMARY KEY (series_key, hour_ts)
);

-- 实时值：SSE 推送与详情页"当前值"的数据源，不参与历史查询。
CREATE TABLE current_value (
    series_key text        PRIMARY KEY,
    device_id  bigint      NOT NULL,
    value      double precision,
    text_value text,
    labels     jsonb       NOT NULL DEFAULT '{}',
    ts         timestamptz NOT NULL
);
CREATE INDEX current_value_device_idx ON current_value (device_id);

CREATE TABLE settings (
    key   text PRIMARY KEY,
    value text NOT NULL
);
