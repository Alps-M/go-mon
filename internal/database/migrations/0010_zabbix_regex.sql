-- 0010_zabbix_regex.sql: 全局正则重构为 Zabbix 多子表达式模型
-- 一个命名正则 = 名称 + 有序子表达式列表；每个子表达式：
--   expr_type: included（字符串已包含）| any_included（任何字符串已包含，按 delimiter 分隔）
--            | not_included（字符串未包含）| true（结果为真，正则命中）
--            | false（结果为假，正则未命中）
--   case_sensitive: 是否区分大小写
-- 组合语义：所有子表达式求值结果 AND（对齐 Zabbix Combined result）。
-- 旧单表达式数据迁移为 type='true' 的单个子表达式。

CREATE TABLE global_regex_exprs (
    name           text        NOT NULL,
    position       int         NOT NULL DEFAULT 0,
    expr_type      text        NOT NULL DEFAULT 'true',
    expression     text        NOT NULL,
    case_sensitive boolean     NOT NULL DEFAULT false,
    delimiter      text        NOT NULL DEFAULT ',',
    description    text        NOT NULL DEFAULT '',
    updated_at     timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (name, position)
);

INSERT INTO global_regex_exprs (name, position, expr_type, expression, case_sensitive, description)
SELECT name, 0, 'true', expression, false, COALESCE(description, '')
FROM global_regexes;

DROP TABLE global_regexes;

ALTER TABLE global_regex_exprs RENAME TO global_regexes;
