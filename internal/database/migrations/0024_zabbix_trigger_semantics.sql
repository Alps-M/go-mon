-- 触发器语义全面对齐 Zabbix（问题表达式 / OK 事件生成 / 手动关闭）：
--   1. OK 事件生成模式（OK event generation）：expression | recovery_expression | none
--   2. 手动关闭开关（Zabbix Allow manual close）
--   3. 独立触发器退场：告警页不再提供手工创建触发器，全部触发器
--      在模板 YAML triggers 段定义并随模板同步（template_id 非空的行）；
--      存量手工规则（template_id IS NULL）按产品决策下线删除（事件级联删除）。

ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS recovery_mode text NOT NULL DEFAULT 'expression';
ALTER TABLE alert_rules ADD COLUMN IF NOT EXISTS manual_close boolean NOT NULL DEFAULT false;

-- 存量模板同步触发器：配置了恢复表达式的行回填为 recovery_expression 模式。
UPDATE alert_rules SET recovery_mode = 'recovery_expression'
WHERE recovery_expr <> '' AND template_id IS NOT NULL AND trigger_key <> '';

-- 删除独立触发器（模板外手工规则）：事件与通知级联由 FK 处理。
DELETE FROM alert_rules WHERE template_id IS NULL;
