-- 0057: 设备 LLDP 邻居快照表（整改 F-3 LLDP/邻居自动拓扑）
-- agent 周期轮询 lldpRemTable 后整体上报，hub 以快照语义替换（先删后插），
-- 无需版本管理；设备删除时级联清理。
CREATE TABLE IF NOT EXISTS device_neighbors (
    id              BIGINT GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    device_id       BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    local_port      TEXT   NOT NULL DEFAULT '', -- 本地端口标识（lldpLocPortId）
    local_port_desc TEXT   NOT NULL DEFAULT '', -- 本地端口描述（lldpLocPortDesc）
    chassis_id      TEXT   NOT NULL DEFAULT '', -- 对端 chassis id（MAC/IP/名称）
    port_id         TEXT   NOT NULL DEFAULT '', -- 对端端口标识
    port_desc       TEXT   NOT NULL DEFAULT '', -- 对端端口描述
    sys_name        TEXT   NOT NULL DEFAULT '', -- 对端系统名
    sys_desc        TEXT   NOT NULL DEFAULT '', -- 对端系统描述
    mgmt_addr       TEXT   NOT NULL DEFAULT '', -- 对端管理地址
    updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_device_neighbors_device ON device_neighbors (device_id);
-- 拓扑连线生成按对端管理地址/系统名反查设备（部分索引，空值不建）
CREATE INDEX IF NOT EXISTS idx_device_neighbors_mgmt ON device_neighbors (mgmt_addr) WHERE mgmt_addr <> '';
CREATE INDEX IF NOT EXISTS idx_device_neighbors_sysname ON device_neighbors (sys_name) WHERE sys_name <> '';
