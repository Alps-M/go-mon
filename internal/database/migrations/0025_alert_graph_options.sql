-- 0025_alert_graph_options.sql: 告警附图选项两处细化（对齐 Zabbix/Grafana 告警邮件附图配置）：
--   1. alert_rules.graph_window：触发器级图形时间窗（"5m"/"15m"/"1h"…，空=跟随动作/默认 1h）。
--      触发器离事件源最近，配置后覆盖动作步骤级 GraphWindow 与全局默认。
--   2. alert_channels.attach_graph：渠道（告警模板）是否随消息附告警图，
--      存量行为恒附带，因此默认 true 兼容。
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS graph_window text NOT NULL DEFAULT '';
ALTER TABLE alert_channels ADD COLUMN IF NOT EXISTS attach_graph boolean NOT NULL DEFAULT true;
