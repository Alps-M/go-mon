-- 连线线条样式：solid 实线 / dashed 虚线 / dotted 点线 / flow 流动虚线 / pulse 呼吸闪烁。
-- 空 = 实线（历史数据默认）。
ALTER TABLE topo_links ADD COLUMN style TEXT NOT NULL DEFAULT '';
