-- 0015_device_card_layout.sql: 设备卡片布局持久化。
-- 用户在设备信息页拖拽/缩放卡片后，布局按设备独立保存（JSONB）。
-- 布局结构：[{ "key": "name|type", "x": 0, "y": 0, "w": 6, "h": 4, "minW": 2, "minH": 2 }]
-- key 为卡片唯一标识（name+type，同名不同类型卡片共存时各自独立定位）。
-- 空值或缺失布局时前端按默认顺序排列，不阻塞渲染。

ALTER TABLE devices ADD COLUMN IF NOT EXISTS card_layout jsonb NOT NULL DEFAULT '[]'::jsonb;
