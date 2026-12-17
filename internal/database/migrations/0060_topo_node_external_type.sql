-- 0060: topo_nodes.node_type 允许 external（未纳管 LLDP 邻居落位元素）。
-- 拖动过位置的虚拟节点以 node_type='external' + identity_key（LLDP 身份键）落库，
-- graph 生成时按身份键命中复用坐标；约束更新放行新类型。
ALTER TABLE topo_nodes DROP CONSTRAINT IF EXISTS topo_nodes_node_type_chk;
ALTER TABLE topo_nodes ADD CONSTRAINT topo_nodes_node_type_chk
  CHECK (node_type = ANY (ARRAY['device'::text, 'image'::text, 'external'::text]));
