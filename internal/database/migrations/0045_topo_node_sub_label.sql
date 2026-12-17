-- 节点下方自定义文字（Zabbix Maps 标签扩展同思路）：设备/图片元素均可在图标下方
-- 显示一行自定义文字。设备节点的文字支持指标宏 {指标键}（本设备实时值，格式化+单位），
-- 后端渲染图数据时提取宏引用的指标键查 current_value 下发 node_values；非指标键的
-- {…} 片段与图片元素的文字一律按字面显示。
ALTER TABLE topo_nodes ADD COLUMN IF NOT EXISTS sub_label text NOT NULL DEFAULT '';
