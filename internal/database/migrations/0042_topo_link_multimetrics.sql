-- 连线多指标 + 利用率着色：单值 metric_a/b 升级为 JSONB 数组（顺序=槽位序），
-- 新增每侧带宽上限（bps，0=未配置）用于利用率计算。旧单值迁移为单元素数组。
ALTER TABLE topo_links ADD COLUMN metrics_a jsonb NOT NULL DEFAULT '[]';
ALTER TABLE topo_links ADD COLUMN metrics_b jsonb NOT NULL DEFAULT '[]';
ALTER TABLE topo_links ADD COLUMN bandwidth_a bigint NOT NULL DEFAULT 0;
ALTER TABLE topo_links ADD COLUMN bandwidth_b bigint NOT NULL DEFAULT 0;

UPDATE topo_links SET metrics_a = CASE WHEN metric_a = '' THEN '[]'::jsonb ELSE jsonb_build_array(metric_a) END;
UPDATE topo_links SET metrics_b = CASE WHEN metric_b = '' THEN '[]'::jsonb ELSE jsonb_build_array(metric_b) END;

ALTER TABLE topo_links DROP COLUMN metric_a, DROP COLUMN metric_b;
