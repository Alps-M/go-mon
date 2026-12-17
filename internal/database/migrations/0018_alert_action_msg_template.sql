-- 0018_alert_action_msg_template.sql: 动作级消息模板（Zabbix 宏风格）。
-- msg_title/msg_body 为 Zabbix 宏模板（{{ITEM.VALUE}}/{{HOST.NAME}} 等），
-- 空值时渠道用内置默认模板。

ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_title text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_body  text NOT NULL DEFAULT '';
