package tsdb

// retention.go：数据生命周期（TimescaleDB 策略 job + per-metric 补充删除）。
// 生命周期模型（对齐 Zabbix history/trends）：
//   - raw（samples）与 cagg_5m / cagg_1h 各自挂独立的 retention job，
//     参数（天数）可经 Web 设置页修改：写 settings + alter_job 在线生效，无需重启。
//   - 默认值对齐 Zabbix：raw 90d（history）/ 1h 365d（trends）/ 5m 180d / 压缩 7d。
//   - 模板指标级 history_days < 全局 raw 保留时，由 housekeeper 按 series 前缀
//     补充删除（TimescaleDB retention job 是全表粒度，无法表达 per-metric 差异）。
//   - 分区创建/DROP、趋势聚合全部由 TimescaleDB 后台 job 自治，自研调度下线。

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/domain"
)

// RetentionConfig 是数据保留策略参数（天数）。
type RetentionConfig struct {
	RawDays         int // raw（samples）保留天数（默认 90，Zabbix history）
	FiveMinDays     int // 5 分钟聚合保留天数（默认 180）
	OneHourDays     int // 1 小时聚合保留天数（默认 365，Zabbix trends）
	CompressionDays int // raw 压缩起始天数（默认 7，Zabbix TimescaleDB 集成默认）
}

// DefaultRetention 返回默认保留策略。
func DefaultRetention() RetentionConfig {
	return RetentionConfig{RawDays: 90, FiveMinDays: 180, OneHourDays: 365, CompressionDays: 7}
}

// settings 键（配置持久化；Web 设置页经 PUT /api/retention 更新）。
const (
	settingRawDays         = "tsdb_raw_days"
	settingFiveMinDays     = "tsdb_5m_days"
	settingOneHourDays     = "tsdb_1h_days"
	settingCompressionDays = "tsdb_compression_days"
)

// LoadRetention 从 settings 读取保留配置；未配置的键回退 base 对应值。
func LoadRetention(ctx context.Context, pool *pgxpool.Pool, base RetentionConfig) (RetentionConfig, error) {
	cfg := base
	for key, dst := range map[string]*int{
		settingRawDays:         &cfg.RawDays,
		settingFiveMinDays:     &cfg.FiveMinDays,
		settingOneHourDays:     &cfg.OneHourDays,
		settingCompressionDays: &cfg.CompressionDays,
	} {
		var raw string
		err := pool.QueryRow(ctx, `SELECT value FROM settings WHERE key = $1`, key).Scan(&raw)
		if err != nil {
			continue // 无记录：保持默认
		}
		if n, perr := strconv.Atoi(raw); perr == nil && n > 0 {
			*dst = n
		}
	}
	return cfg, nil
}

// SaveRetention 将配置写入 settings（PUT /api/retention 用）。
func SaveRetention(ctx context.Context, pool *pgxpool.Pool, cfg RetentionConfig) error {
	for key, val := range map[string]int{
		settingRawDays:         cfg.RawDays,
		settingFiveMinDays:     cfg.FiveMinDays,
		settingOneHourDays:     cfg.OneHourDays,
		settingCompressionDays: cfg.CompressionDays,
	} {
		if _, err := pool.Exec(ctx, `
			INSERT INTO settings (key, value) VALUES ($1, $2)
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value
		`, key, strconv.Itoa(val)); err != nil {
			return fmt.Errorf("tsdb: save retention %s: %w", key, err)
		}
	}
	return nil
}

// ApplyRetentionPolicies 将 TimescaleDB 后台 job 参数对齐到配置（启动时 + Web 保存后调用）。
// job 存在则 alter_job 在线更新；不存在则重建策略（幂等）。无停机影响。
func ApplyRetentionPolicies(ctx context.Context, pool *pgxpool.Pool, cfg RetentionConfig) error {
	retentionTargets := []struct {
		hypertable string
		days       int
	}{
		{"samples", cfg.RawDays},
		{"cagg_5m", cfg.FiveMinDays},
		{"cagg_1h", cfg.OneHourDays},
	}
	for _, t := range retentionTargets {
		if err := alterOrCreatePolicy(ctx, pool, "policy_retention", t.hypertable, "drop_after", daysInterval(t.days),
			func() error {
				return execSimple(ctx, pool, `SELECT add_retention_policy($1::regclass, INTERVAL $2)`, t.hypertable, daysInterval(t.days))
			},
		); err != nil {
			return err
		}
	}
	// compression：compress_after。
	if err := alterOrCreatePolicy(ctx, pool, "policy_compression", "samples", "compress_after", daysInterval(cfg.CompressionDays),
		func() error {
			return execSimple(ctx, pool, `SELECT add_compression_policy($1::regclass, INTERVAL $2)`, "samples", daysInterval(cfg.CompressionDays))
		},
	); err != nil {
		return err
	}
	return nil
}

// alterOrCreatePolicy 按 (proc_name, hypertable) 定位 job：存在则 alter_job 更新间隔参数，
// 不存在则调用 create 建策略。多次调用幂等。
// alter_job 的 config 会整体替换原配置，必须携带原 config 中的 hypertable_id
// （缺失报 "could not find hypertable_id in config"）；间隔键为 drop_after（retention）
// 或 compress_after（compression），值用天数字符串（与 add_*_policy 产物格式一致）。
func alterOrCreatePolicy(ctx context.Context, pool *pgxpool.Pool, procName, hypertable, intervalKey, intervalVal string, create func() error) error {
	var jobID int64
	var htID sql.NullInt64
	err := pool.QueryRow(ctx, `
		SELECT job_id, config -> 'hypertable_id'
		FROM timescaledb_information.jobs
		WHERE proc_name = $1 AND hypertable_name = $2
		LIMIT 1
	`, procName, hypertable).Scan(&jobID, &htID)
	if err != nil {
		// job 不存在（策略被删除）：重建。
		if cerr := create(); cerr != nil {
			return fmt.Errorf("tsdb: recreate %s for %s: %w", procName, hypertable, cerr)
		}
		return nil
	}
	if !htID.Valid {
		return fmt.Errorf("tsdb: %s job %d (%s) config missing hypertable_id", procName, jobID, hypertable)
	}
	config := fmt.Sprintf(`{"hypertable_id": %d, %q: %q}`, htID.Int64, intervalKey, intervalVal)
	if _, err := pool.Exec(ctx, `SELECT alter_job($1, config => $2::jsonb)`, jobID, config); err != nil {
		return fmt.Errorf("tsdb: alter %s job %d (%s): %w", procName, jobID, hypertable, err)
	}
	return nil
}

// execSimple 执行策略重建语句。
func execSimple(ctx context.Context, pool *pgxpool.Pool, sql string, args ...any) error {
	_, err := pool.Exec(ctx, sql, args...)
	return err
}

// daysToMicros 天数 → TimescaleDB interval 微秒序列化值。
func daysToMicros(days int) int64 { return int64(days) * 86400 * int64(time.Microsecond) }

// daysInterval 天数 → PostgreSQL interval 字面量（add_*_policy 用）。
func daysInterval(days int) string { return strconv.Itoa(days) + " days" }

// PlansProvider 提供全部设备编译后的采集计划（housekeeper 由此推导 per-metric 保留期）。
type PlansProvider func(ctx context.Context) ([]domain.CollectionPlan, error)

// RunHousekeeperLoop 周期执行 per-metric raw 补充删除，直到 ctx 取消。
func RunHousekeeperLoop(ctx context.Context, pool *pgxpool.Pool, cfg RetentionConfig, plansFn PlansProvider, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := deleteRawPerMetric(ctx, pool, cfg, plansFn); err != nil {
				slog.Warn("tsdb: per-metric raw delete failed, will retry next tick", "err", err)
			}
		}
	}
}

// rawCutoffDays 返回单个指标的 raw 保留天数（Zabbix override 语义：
// metric.history_days 显式配置时生效，否则回退全局默认）。
// 纯函数供测试。
func rawCutoffDays(m domain.MetricDef, cfg RetentionConfig) int {
	if m.HistoryDays != nil && *m.HistoryDays > 0 {
		return *m.HistoryDays
	}
	return cfg.RawDays
}

// deriveRawCutoffs 推导需要 per-metric 补充删除的 series 前缀与截止线：
// 仅 history_days 显式配置且小于全局 raw 保留的指标（其余交给全局 retention job 兜底）。
// 纯函数供测试。
func deriveRawCutoffs(plans []domain.CollectionPlan, cfg RetentionConfig, now time.Time) map[string]time.Time {
	out := map[string]time.Time{}
	for _, p := range plans {
		for _, g := range p.Groups {
			for _, m := range g.Metrics {
				if m.HistoryDays == nil || *m.HistoryDays <= 0 || *m.HistoryDays >= cfg.RawDays {
					continue // 全局 retention job 兜底
				}
				out[rawSeriesPrefix(p.DeviceID, g.Name, m.Symbol)] = now.AddDate(0, 0, -*m.HistoryDays)
			}
		}
	}
	return out
}

// rawSeriesPrefix 生成 series key 前缀："d{id}/{group}/{symbol}/"。
func rawSeriesPrefix(deviceID int64, group, symbol string) string {
	return "d" + strconv.FormatInt(deviceID, 10) + "/" + group + "/" + symbol + "/"
}

// rawDeleteBatch 是 per-metric raw 删除的单批行数。
const rawDeleteBatch = 5000

// deleteRawPerMetric 按指标保留期批量删除过期 raw 行（批次循环至删尽）。
// plans 加载失败时跳过本轮（全局 retention job 仍在兜底）。
func deleteRawPerMetric(ctx context.Context, pool *pgxpool.Pool, cfg RetentionConfig, plansFn PlansProvider) error {
	plans, err := plansFn(ctx)
	if err != nil {
		return nil
	}
	cutoffs := deriveRawCutoffs(plans, cfg, time.Now().UTC())
	for prefix, cutoff := range cutoffs {
		if err := deleteRawByPrefix(ctx, pool, prefix, cutoff); err != nil {
			return err
		}
	}
	return nil
}

// deleteRawByPrefix 分批删除一个 series 前缀下的过期行。
func deleteRawByPrefix(ctx context.Context, pool *pgxpool.Pool, prefix string, cutoff time.Time) error {
	for {
		tag, err := pool.Exec(ctx, `
			DELETE FROM samples WHERE ctid IN (
				SELECT ctid FROM samples
				WHERE series_key LIKE $1 AND ts < $2
				LIMIT $3
			)
		`, prefix+"%", cutoff, rawDeleteBatch)
		if err != nil {
			return fmt.Errorf("tsdb: delete raw %s: %w", prefix, err)
		}
		if tag.RowsAffected() < rawDeleteBatch {
			return nil
		}
	}
}
