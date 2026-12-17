-- 0023_action_conditions_ops.sql: 告警动作升级为 Zabbix「告警→动作」模型：
--   1) event_source 事件源（trigger 触发器动作 / discovery 自动发现动作）；
--   2) conditions 条件列表（对齐 Zabbix action condition：类型/操作符/值多行，all/any 组合）；
--   3) operations 操作列表（对齐 Zabbix action operation：延迟执行 + 周期重复 + 渠道 + 消息覆盖）。
-- 旧 match/channel_ids/send_interval/escalate_* 列保留：读取时为空则由旧列合成，
-- 引擎以 operations 为唯一事实来源；前端保存时同时回写旧列保证兼容。

ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS event_source text NOT NULL DEFAULT 'trigger';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS conditions   jsonb NOT NULL DEFAULT '[]'::jsonb;
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS calc_type    text  NOT NULL DEFAULT 'all';
ALTER TABLE alert_actions ADD COLUMN IF NOT EXISTS operations   jsonb NOT NULL DEFAULT '[]'::jsonb;
