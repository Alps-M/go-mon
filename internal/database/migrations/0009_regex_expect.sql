-- 0009_regex_expect.sql: 全局正则对齐 Zabbix 的表达式结果语义
-- expect = 'true'（默认）：正则命中 → 结果为真（Result is TRUE）
-- expect = 'false'：正则命中 → 结果为假（Result is FALSE，即"匹配即排除"语义的反向）

ALTER TABLE global_regexes ADD COLUMN IF NOT EXISTS expect text NOT NULL DEFAULT 'true';
