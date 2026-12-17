-- 设备状态迁移历史：每次设备采集可用性状态变化追加一行，
-- 作为 SLA/可用性统计（在线率、宕机时长）的数据源。
CREATE TABLE IF NOT EXISTS device_status_history (
    id        BIGSERIAL PRIMARY KEY,
    device_id BIGINT NOT NULL,
    status    TEXT NOT NULL, -- available | unreachable | unknown
    at        TIMESTAMPTZ NOT NULL DEFAULT now()
);
CREATE INDEX IF NOT EXISTS idx_dsh_device_at ON device_status_history (device_id, at);
