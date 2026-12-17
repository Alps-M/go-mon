-- 0008_global_vars.sql: 全局宏与全局正则表达式（参考 Zabbix 全局宏设计）
-- global_macros:  设备认证字段（host/community/v3 user）与过滤器可引用 {$NAME}
-- global_regexes: 命名正则，模板 LLD filter 中以 @name 引用
-- devices.macros: 设备级宏（覆盖全局/模板同名宏）

CREATE TABLE IF NOT EXISTS global_macros (
    name        text PRIMARY KEY,
    value       text NOT NULL,
    description text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS global_regexes (
    name        text PRIMARY KEY,
    expression  text NOT NULL,
    description text NOT NULL DEFAULT '',
    updated_at  timestamptz NOT NULL DEFAULT now()
);

ALTER TABLE devices ADD COLUMN IF NOT EXISTS macros jsonb NOT NULL DEFAULT '{}';
