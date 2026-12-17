-- 卡片模板可关联监控模板：设备挂载卡片模板后自动启用关联的采集模板。
ALTER TABLE card_templates ADD COLUMN template_ids bigint[] NOT NULL DEFAULT '{}';
