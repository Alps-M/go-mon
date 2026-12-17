-- 0013_trend_storage.sql: M5 存储与生命周期重构（对齐 Zabbix history/trends 分存 + 分区化）。
-- 1) samples_chunk 分区化重建（按天 RANGE 分区，新增 updated 列供趋势 rollup 水位判断）
-- 2) 新增趋势表 samples_5m / samples_1h（Zabbix trends 语义：min/avg/max）
-- 3) 废除设备级保留天数（由模板指标 history_days + 全局配置管理）

-- 1. raw 表分区化重建（PG 不支持原地 ALTER 为分区表）
ALTER TABLE samples_chunk RENAME TO samples_chunk_old;

CREATE TABLE samples_chunk (
    series_key text        NOT NULL,
    hour_ts    timestamptz NOT NULL,
    points     int         NOT NULL,
    blob       bytea       NOT NULL,
    updated    timestamptz NOT NULL DEFAULT now(), -- flush/补传时刷新，rollup 据此选择重聚合 chunk
    PRIMARY KEY (series_key, hour_ts)
) PARTITION BY RANGE (hour_ts);

-- 迁移时点相对范围建日分区（-30d ~ +3d），此后由分区管理器滚动预建；
-- 超出范围的存量行落入 DEFAULT 分区兜底。
DO $$
DECLARE d date;
BEGIN
    FOR d IN SELECT generate_series(CURRENT_DATE - 30, CURRENT_DATE + 3, '1 day')::date LOOP
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS samples_chunk_d%s PARTITION OF samples_chunk FOR VALUES FROM (%L) TO (%L)',
            to_char(d, 'YYYYMMDD'), d, d + 1);
    END LOOP;
END $$;

CREATE TABLE samples_chunk_default PARTITION OF samples_chunk DEFAULT;

INSERT INTO samples_chunk (series_key, hour_ts, points, blob, updated)
    SELECT series_key, hour_ts, points, blob, now() FROM samples_chunk_old;

DROP TABLE samples_chunk_old;

-- 2. 趋势表（5 分钟 / 1 小时桶，Zabbix trends 同款 min/avg/max）
CREATE TABLE samples_5m (
    series_key text        NOT NULL,
    bucket_ts  timestamptz NOT NULL,
    minv       real        NOT NULL,
    avgv       real        NOT NULL,
    maxv       real        NOT NULL,
    points     int         NOT NULL,
    PRIMARY KEY (series_key, bucket_ts)
) PARTITION BY RANGE (bucket_ts);

DO $$
DECLARE d date;
BEGIN
    FOR d IN SELECT generate_series(CURRENT_DATE, CURRENT_DATE + 3, '1 day')::date LOOP
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS samples_5m_d%s PARTITION OF samples_5m FOR VALUES FROM (%L) TO (%L)',
            to_char(d, 'YYYYMMDD'), d, d + 1);
    END LOOP;
END $$;

CREATE TABLE samples_1h (
    series_key text        NOT NULL,
    bucket_ts  timestamptz NOT NULL,
    minv       real        NOT NULL,
    avgv       real        NOT NULL,
    maxv       real        NOT NULL,
    points     int         NOT NULL,
    PRIMARY KEY (series_key, bucket_ts)
) PARTITION BY RANGE (bucket_ts);

DO $$
DECLARE m date;
BEGIN
    FOR m IN SELECT generate_series(date_trunc('month', CURRENT_DATE)::date,
                                    date_trunc('month', CURRENT_DATE) + INTERVAL '2 month', '1 month')::date LOOP
        EXECUTE format(
            'CREATE TABLE IF NOT EXISTS samples_1h_m%s PARTITION OF samples_1h FOR VALUES FROM (%L) TO (%L)',
            to_char(m, 'YYYYMM'), m, m + INTERVAL '1 month');
    END LOOP;
END $$;

-- 3. 废除设备级保留天数（Zabbix 语义：item history_days + 全局配置）
ALTER TABLE devices DROP COLUMN IF EXISTS retention_days;
