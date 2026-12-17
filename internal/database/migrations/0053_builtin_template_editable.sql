-- 内置模板可编辑（对齐 Zabbix：内置 = 部署时预置，仍可修改/删除）。
-- user_modified 标记内置模板已被用户定制：启动同步不再用发布物覆盖该模板
-- （含 YAML 触发器段），用户的修改在重启/升级后保留；未定制的内置模板
-- 仍随发布物升级自动对齐。删除内置模板经 settings 登记墓碑，重启不复活。
ALTER TABLE templates ADD COLUMN IF NOT EXISTS user_modified BOOLEAN NOT NULL DEFAULT false;
