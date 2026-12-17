-- 0011_builtin_flag.sql: 内置宏/正则保护标记（对齐 Zabbix 内置正则不可删除的设计）
-- builtin=true 的条目：删除接口返回 409（可编辑值）；重新部署时种子自动恢复缺失项。

ALTER TABLE global_macros ADD COLUMN IF NOT EXISTS builtin boolean NOT NULL DEFAULT false;
ALTER TABLE global_regexes ADD COLUMN IF NOT EXISTS builtin boolean NOT NULL DEFAULT false;

-- 标记现有预置项
UPDATE global_macros SET builtin = true WHERE name IN (
    'SNMP_MIB2', 'IF_TABLE', 'IF_XTABLE', 'ENTITY_MIB', 'SNMP_PORT', 'SNMP_TIMEOUT'
);
UPDATE global_regexes SET builtin = true WHERE name IN (
    'nullif', 'physicalif', 'vlanif', 'mgmtif', 'tunnelif', 'dialerif', 'nonphysicalif'
);
