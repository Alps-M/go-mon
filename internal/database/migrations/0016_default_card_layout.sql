-- 0016_default_card_layout.sql: 设备默认卡片布局。
-- 「存为默认」把当前布局快照为该设备的默认版式；此后「重置」恢复到该版式
-- 而非系统出厂默认。未设置时重置行为不变（系统默认流式布局）。

ALTER TABLE devices ADD COLUMN IF NOT EXISTS default_card_layout jsonb;
