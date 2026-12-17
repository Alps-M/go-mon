-- 触发器依赖（Zabbix trigger dependency 简化版）：
-- 下游触发器（rule_id）依赖上游触发器（depends_on），上游存在 firing 事件时
-- 下游命中不再发送通知（事件照常记录）。依赖关系由模板 YAML triggers 段的
-- depends_on 字段在模板同步时全量重建（SyncTemplateTriggers），不走手工 API。
CREATE TABLE IF NOT EXISTS alert_rule_deps (
    rule_id    BIGINT NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
    depends_on BIGINT NOT NULL REFERENCES alert_rules(id) ON DELETE CASCADE,
    PRIMARY KEY (rule_id, depends_on),
    CHECK (rule_id <> depends_on)
);
CREATE INDEX IF NOT EXISTS idx_rule_deps_dep ON alert_rule_deps (depends_on);
