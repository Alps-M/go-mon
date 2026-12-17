-- 0014_timescaledb.sql: TimescaleDB 时序存储重构（M7）。
-- 1) 废弃 blob chunk 与自研趋势表（samples_chunk / samples_5m / samples_1h），
--    旧数据按决策不迁移（一次切换，从新库起算）
-- 2) 新建 samples hypertable（行存 append-only，PK(series_key, ts)，chunk 1 天）
-- 3) 两级连续聚合 cagg_5m / cagg_1h（Zabbix trends 语义；1h 层用 sum/n 加权平均，
--    杜绝「平均的平均」误差）
-- 4) 压缩与保留策略：默认值对齐 Zabbix（raw 90d / 5m 180d / 1h 365d / 压缩 7d），
--    hub 启动时按 settings 表配置 alter_job 在线对齐（Web 设置页可改）
-- 依赖：TimescaleDB 扩展由 database.Migrate 在迁移事务之外预先创建。

-- 1. 旧时序表整体废弃（新库中为空表；旧库不应再挂新二进制启动）
DROP TABLE IF EXISTS samples_chunk CASCADE;
DROP TABLE IF EXISTS samples_5m CASCADE;
DROP TABLE IF EXISTS samples_1h CASCADE;

-- 2. 原始样本 hypertable（append-only；同秒重传 upsert 兜底）
CREATE TABLE samples (
    series_key text              NOT NULL,
    ts          timestamptz      NOT NULL,
    value       double precision NOT NULL,
    PRIMARY KEY (series_key, ts)
);
SELECT create_hypertable('samples', 'ts', chunk_time_interval => INTERVAL '1 day');

-- 列存压缩：按 series 分段、段内按时间排序（监控数据压缩比 10x+）。
ALTER TABLE samples SET (
    timescaledb.compress,
    timescaledb.compress_segmentby = 'series_key',
    timescaledb.compress_orderby = 'ts'
);
SELECT add_compression_policy('samples', INTERVAL '7 days');

-- 3a. 5 分钟连续聚合（携带 sum/n 支撑上层加权平均）。
-- real-time 模式（materialized_only 显式置 false，本镜像默认值为 t）：
-- 查询自动合并未物化最新数据，自研「趋势表 + raw 尾部拼接」问题结构性消失。
-- GROUP BY 用序号：层级 cagg 校验对「桶列同名别名 + 按名分组」存在已知 bug
-- （timescaledb#5185，2.30.2 仍复现），序号写法绕过。
CREATE MATERIALIZED VIEW cagg_5m
WITH (timescaledb.continuous, timescaledb.materialized_only = false) AS
SELECT series_key,
       time_bucket(INTERVAL '5 minutes', ts) AS bucket,
       min(value) AS minv,
       avg(value) AS avgv,
       max(value) AS maxv,
       sum(value) AS sumv,
       count(*)   AS n
FROM samples
GROUP BY 1, 2
WITH NO DATA;

-- start_offset 3d：覆盖 agent spool 48h 补传窗口 + 裕量（乱序补传必须落进重算窗口）。
SELECT add_continuous_aggregate_policy('cagg_5m',
    start_offset      => INTERVAL '3 days',
    end_offset        => INTERVAL '10 minutes',
    schedule_interval => INTERVAL '5 minutes');

-- 3b. 1 小时连续聚合（层级 cagg，基于 5m；sum/n 加权平均杜绝「平均的平均」）。
-- 别名 bucket 与输入列同名会触发 #5185 校验 bug，必须用序号分组。
CREATE MATERIALIZED VIEW cagg_1h
WITH (timescaledb.continuous, timescaledb.materialized_only = false) AS
SELECT series_key,
       time_bucket(INTERVAL '1 hour', bucket) AS bucket,
       min(minv)                     AS minv,
       sum(sumv) / NULLIF(sum(n), 0) AS avgv,
       max(maxv)                     AS maxv,
       sum(n)                        AS n
FROM cagg_5m
GROUP BY 1, 2
WITH NO DATA;

SELECT add_continuous_aggregate_policy('cagg_1h',
    start_offset      => INTERVAL '7 days',
    end_offset        => INTERVAL '1 hour',
    schedule_interval => INTERVAL '30 minutes');

-- 4. 保留策略（默认值；Web 设置页经 alter_job 在线调整）
SELECT add_retention_policy('samples', INTERVAL '90 days');
SELECT add_retention_policy('cagg_5m', INTERVAL '180 days');
SELECT add_retention_policy('cagg_1h', INTERVAL '365 days');
