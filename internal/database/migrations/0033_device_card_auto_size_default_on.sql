-- 0033: 卡片自动尺寸改为全设备默认开启（用户反馈默认打开）。
-- 存量设备统一置 true（用户此前手动关闭的设备也会被打开；
-- 如需关闭可在设备编辑表单逐台关闭，再经详情页重置布局回固定尺寸）。
ALTER TABLE devices ALTER COLUMN card_auto_size SET DEFAULT true;
UPDATE devices SET card_auto_size = true;
