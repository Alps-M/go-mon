-- 0020_alert_scene_templates.sql: 告警动作场景模板 + 触发器表达式（迭代2）。
-- 对齐 Zabbix action operation：Problem/Recovery/Update/Discovery 四类场景独立消息模板。
-- 对齐 Zabbix trigger：规则支持表达式+恢复表达式（防抖动滞后区）。

-- 动作加场景模板列（空=内置默认模板）
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_problem_title  text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_problem_body   text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_recovery_title text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_recovery_body  text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_update_title    text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_update_body     text NOT NULL DEFAULT '';

-- 规则加表达式+恢复表达式+持续时间窗口（兼容旧 operator+threshold）
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS for_duration  int  NOT NULL DEFAULT 0;
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS expr           text NOT NULL DEFAULT '';
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS recovery_expr  text NOT NULL DEFAULT '';
