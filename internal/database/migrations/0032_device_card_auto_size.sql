-- 0032: 设备级「卡片自动尺寸」开关（devices.card_auto_size）。
-- 开启后详情页在「用户未手动保存过布局」时按内容自然高度渲染
-- （表格卡按行数自适应，超出上限内部滚动）；手动布局保存后以手动为准。
-- SNMP 设备默认关闭（保持既有固定尺寸观感）；host 设备默认开启
-- （beszel 式面板的主战场：文件系统/网络接口表随真实行数自适应）。
ALTER TABLE devices ADD COLUMN card_auto_size boolean NOT NULL DEFAULT false;
UPDATE devices SET card_auto_size = true WHERE kind = 'host';
