package tsdb

// store.go：样本缓冲与批量写入。
// 写入模型为 append-only hypertable 行（TimescaleDB）：
// Flush 时经临时表 COPY 批量写入，同秒重传以 ON CONFLICT upsert 兜底。
// 不再有「读旧块→合并→重写」路径，写入成本与新增行数线性相关。

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"go-mon/internal/domain"
)

// Point 是对外查询结果：绝对时间戳与数值。
// Min/Max 仅趋势数据源（cagg_5m/cagg_1h）填充：min/max 聚合值（图例统计用）。
// Valid=false 表示 gapfill 补出的缺口点（前端渲染为断点）。
type Point struct {
	TS    time.Time
	Value float64
	Min   *float64
	Max   *float64
	Valid bool
}

// Store 缓冲实时样本并周期批量写入 samples hypertable。
// 全部写入经单一 goroutine（Run 内定时 Flush），避免多事务竞争。
type Store struct {
	pool          *pgxpool.Pool
	flushInterval time.Duration

	mu      sync.Mutex
	buffer  map[string][]bufSample
	pending int
}

// bufSample 是缓冲中的一条样本。
type bufSample struct {
	TS    time.Time
	Value float64
}

// New 构造 Store。
func New(pool *pgxpool.Pool, flushInterval time.Duration) *Store {
	return &Store{
		pool:          pool,
		flushInterval: flushInterval,
		buffer:        map[string][]bufSample{},
	}
}

// Add 缓冲一条数值样本。文本样本（string/enum 文本）不进时序。
func (s *Store) Add(sample domain.Sample) error {
	if sample.Kind != domain.SampleNumeric {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buffer[sample.SeriesKey] = append(s.buffer[sample.SeriesKey], bufSample{TS: sample.TS, Value: sample.Value})
	s.pending++
	return nil
}

// Run 周期性 flush，直到 ctx 取消；退出前做最后一次 flush。
func (s *Store) Run(ctx context.Context) {
	ticker := time.NewTicker(s.flushInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			_ = s.Flush(ctx) // 退出路径的 flush 失败只忽略：进程即将结束
			return
		case <-ticker.C:
			if err := s.Flush(ctx); err != nil {
				continue // 保留缓冲，下一周期重试
			}
		}
	}
}

// Flush 将缓冲样本批量写入 samples（临时表 COPY + upsert）。
// 同 series 同秒多次上报时后写覆盖先写（与旧 blob 合并语义一致）。
func (s *Store) Flush(ctx context.Context) error {
	s.mu.Lock()
	if s.pending == 0 {
		s.mu.Unlock()
		return nil
	}
	pending := s.buffer
	s.buffer = map[string][]bufSample{}
	s.pending = 0
	s.mu.Unlock()

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return s.requeue(pending, err)
	}
	defer tx.Rollback(ctx)

	// 临时表承接本批全部样本（去重保后写：按 (series_key, ts) 取末条）。
	if _, err := tx.Exec(ctx, `
		CREATE TEMP TABLE batch_samples (
			series_key text NOT NULL,
			ts          timestamptz NOT NULL,
			value       double precision NOT NULL
		) ON COMMIT DROP
	`); err != nil {
		return s.requeue(pending, err)
	}
	rows := make([][]any, 0, s.countOf(pending))
	for key, points := range pending {
		// 同秒重复点只保留最后一条（缓冲内按写入序）。
		seen := map[time.Time]struct{}{}
		for i := len(points) - 1; i >= 0; i-- {
			p := points[i]
			if _, dup := seen[p.TS]; dup {
				continue
			}
			seen[p.TS] = struct{}{}
			rows = append(rows, []any{key, p.TS, p.Value})
		}
	}
	if _, err := tx.CopyFrom(ctx, pgx.Identifier{"batch_samples"}, []string{"series_key", "ts", "value"},
		pgx.CopyFromRows(rows)); err != nil {
		return s.requeue(pending, err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO samples (series_key, ts, value)
		SELECT series_key, ts, value FROM batch_samples
		ON CONFLICT (series_key, ts) DO UPDATE SET value = EXCLUDED.value
	`); err != nil {
		return s.requeue(pending, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return s.requeue(pending, err)
	}
	return nil
}

// countOf 统计缓冲样本总数。
func (s *Store) countOf(pending map[string][]bufSample) int {
	n := 0
	for _, points := range pending {
		n += len(points)
	}
	return n
}

// maxBufferSamples 是 flush 失败重试缓冲的总样本上限（全键合计）：
// DB 长期不可写（宕机/磁盘满/网络分区）时防止内存无限增长——超限丢最旧样本并 ERROR 留痕。
// 按默认采集粒度估算：200 万样本 ≈ 数百设备 × 全指标 × 数十分钟，远大于正常故障恢复窗口。
const maxBufferSamples = 2_000_000

// requeue 在 flush 失败时把数据放回缓冲等待下一周期。
// 总量超过 maxBufferSamples 时按序丢最旧（各键均等收缩），保证失败恢复后
// 新数据优先入库、旧缺口可经报表回填页感知（丢失量打 ERROR 日志）。
func (s *Store) requeue(pending map[string][]bufSample, cause error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for seriesKey, points := range pending {
		s.buffer[seriesKey] = append(points, s.buffer[seriesKey]...)
	}
	s.pending += s.countOf(pending)
	if s.pending > maxBufferSamples {
		excess := s.pending - maxBufferSamples
		dropped := 0
		for seriesKey, points := range s.buffer {
			if excess <= 0 {
				break
			}
			if len(points) <= excess {
				// 整键丢弃
				excess -= len(points)
				dropped += len(points)
				delete(s.buffer, seriesKey)
				continue
			}
			// 键内丢头部（最旧）excess 条，保留尾部新样本；copy 脱离旧底层数组便于 GC。
			// 复制源必须从 excess 开始：跳过头部最旧 excess 条后恰好剩 len-excess 条
			// 新样本填满 keep（此前误取 points[len-excess:] 只拷了 excess 条，
			// keep 尾部被零值占位样本填充，随 flush 产出脏数据）。
			keep := make([]bufSample, len(points)-excess)
			copy(keep, points[excess:])
			dropped += excess
			excess = 0
			s.buffer[seriesKey] = keep
		}
		s.pending -= dropped
		slog.Error("tsdb: flush retry buffer overflow, dropped oldest samples",
			"dropped", dropped, "buffered", s.pending, "cause", cause)
	}
	return cause
}
