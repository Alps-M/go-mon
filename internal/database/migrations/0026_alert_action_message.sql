-- 0026_alert_action_message.sql: 告警动作的自定义消息模板（Zabbix 宏风格）。
-- 存储层读写早已包含 msg_title/msg_body，本迁移补齐缺失列（上轮开发中断遗留；曾与建表迁移同挂 0017 导致空库断链，2026-10-20 让出重号）。

ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_title text NOT NULL DEFAULT '';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS msg_body  text NOT NULL DEFAULT '';
