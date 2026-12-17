-- 0022_template_trigger_sync.sql: 模板触发器同步（对齐 Zabbix：触发器定义在模板上）。
-- 模板 YAML 内嵌 triggers: 段；保存模板时按 trigger_key 同步进 alert_rules
-- （template_id 关联，继承现有告警引擎/事件/通知链路）。

-- 同模板内触发器的稳定标识（同步幂等依据）：空＝手工创建的规则，不受模板同步管辖。
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS trigger_key text NOT NULL DEFAULT '';

-- 每个模板内 trigger_key 唯一，保证多次保存模板的同步是幂等的 upsert。
CREATE UNIQUE INDEX IF NOT EXISTS uq_alert_rules_tpl_key
	ON alert_rules (template_id, trigger_key)
	WHERE template_id IS NOT NULL AND trigger_key <> '';
