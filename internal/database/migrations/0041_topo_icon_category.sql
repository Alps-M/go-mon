-- 拓扑图标分类：自由文本分类标签，空 = 未分类；图标重命名时由存储层级联更新 topo_nodes.icon。
ALTER TABLE topo_icons ADD COLUMN category text NOT NULL DEFAULT '';
