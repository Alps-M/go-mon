-- 拓扑图名称唯一（0061）。
-- 动机：名称重复会让图列表与 Dashboard「选择拓扑图」下拉无法区分两张图
-- （现有调用均按 id 引用，功能不受影响，但违背 users/templates/groups/topo_icons
-- 等实体名称 UNIQUE 的惯例，且妨碍后续按名称检索/导出类功能）。
-- 存量保护：先对重名图自动消歧（同组第 2 张起按 id 序追加 " #N"，首张保留原名），
-- 再建唯一索引；消歧后仍撞名（存量本身含同名 "#N" 尾缀的极端场景）迁移失败整体回滚。
UPDATE topo_maps m
SET name = m.name || ' #' || (
    SELECT count(*) + 1 FROM topo_maps d WHERE d.name = m.name AND d.id < m.id
)
WHERE EXISTS (SELECT 1 FROM topo_maps d WHERE d.name = m.name AND d.id < m.id);

CREATE UNIQUE INDEX topo_maps_name_uniq_idx ON topo_maps (name);
