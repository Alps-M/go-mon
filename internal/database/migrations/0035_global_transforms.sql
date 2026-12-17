-- 0035_global_transforms.sql: 全局预处理模板（发现列文本变换，参考 Zabbix LLD 宏预处理）
-- 发现列 transforms 引用名解析顺序：内置模板 → 模板级定义 → 全局定义；
-- 变更后经 Reload 重编译采集计划下发 agent（与全局宏/正则同链路）。

CREATE TABLE IF NOT EXISTS global_transforms (
    name        text PRIMARY KEY,
    kind        text NOT NULL,
    description text NOT NULL DEFAULT '',
    params      jsonb NOT NULL DEFAULT '{}',
    updated_at  timestamptz NOT NULL DEFAULT now()
);
