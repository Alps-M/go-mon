-- 图片节点支持：拓扑图可添加图片元素（Zabbix image 节点同款思路），
-- 图片节点不关联设备（device_id NULL），node_type 区分设备/图片两类元素。
-- device_id 外键引用保留不变（NULL 不受外键约束）；
-- UNIQUE (map_id, device_id) 在 PostgreSQL 默认 NULLS DISTINCT 下不约束多条 NULL，
-- 即同一图标可重复摆放为多个图片节点，设备节点唯一性语义不变。
ALTER TABLE topo_nodes ALTER COLUMN device_id DROP NOT NULL;
ALTER TABLE topo_nodes ADD COLUMN IF NOT EXISTS node_type text NOT NULL DEFAULT 'device';
ALTER TABLE topo_nodes ADD CONSTRAINT topo_nodes_node_type_chk CHECK (node_type IN ('device', 'image'));
