-- 0021_channel_msg_templates.sql: 渠道级消息模板（对齐 Zabbix Media Type Message Templates）
-- + 触发器关联采集模板（对齐 Zabbix trigger 定义在模板上）。
-- 模板渲染优先级：动作场景模板 > 渠道场景模板 > 内置默认。

ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS msg_problem_title  text NOT NULL DEFAULT '';
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS msg_problem_body   text NOT NULL DEFAULT '';
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS msg_recovery_title text NOT NULL DEFAULT '';
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS msg_recovery_body  text NOT NULL DEFAULT '';
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS msg_update_title    text NOT NULL DEFAULT '';
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS msg_update_body     text NOT NULL DEFAULT '';

-- 触发器关联采集模板（NULL=全局规则，不关联模板）
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS template_id bigint REFERENCES templates(id) ON DELETE SET NULL;
