-- 0052_collection_issues.sql：
-- 采集异常登记表：agent 对「到期触发采集却持续无样本产出」的指标上报缺口
-- （对齐 Zabbix nodata 内部监控思路），hub 按组同步登记（组内每轮全量替换），
-- 供最新数据页统一警示横幅展示；设备删除随外键级联清理。
CREATE TABLE IF NOT EXISTS collection_issues (
    device_id  BIGINT NOT NULL REFERENCES devices(id) ON DELETE CASCADE,
    group_name TEXT   NOT NULL,
    symbol     TEXT   NOT NULL,
    reason     TEXT   NOT NULL,
    since_ts   TIMESTAMPTZ NOT NULL,
    last_seen  TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (device_id, group_name, symbol)
);
