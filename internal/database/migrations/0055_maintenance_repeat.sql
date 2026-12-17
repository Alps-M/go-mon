-- 静默窗口循环排程（Zabbix maintenance period 扩展）：
-- repeat_mode 为空 = 一次性窗口（原语义，start_at~end_at 区间）；
-- daily = 每天按 start_at 的时钟时刻开窗，持续 end_at-start_at 时长；
-- weekly = 每周同星期几同时刻开窗，时长同上；
-- repeat_until 非空时循环在该时刻后停止。
ALTER TABLE alert_maintenances ADD COLUMN IF NOT EXISTS repeat_mode TEXT NOT NULL DEFAULT '';
ALTER TABLE alert_maintenances ADD COLUMN IF NOT EXISTS repeat_until TIMESTAMPTZ;
