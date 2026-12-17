-- 0059: 未纳管 LLDP 邻居虚拟元素的位置持久化。
-- 拓扑 external 元素（node_type='external'，不关联设备）按 identity_key
-- （host:/name:/chassis:，与 LLDP 邻居身份键一致）落库：拖动过的虚拟节点
-- 记住坐标，graph 生成时命中身份键即复用；未拖过的仍动态定位。
ALTER TABLE topo_nodes ADD COLUMN IF NOT EXISTS identity_key text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_topo_nodes_identity ON topo_nodes (map_id, identity_key) WHERE identity_key <> '';
