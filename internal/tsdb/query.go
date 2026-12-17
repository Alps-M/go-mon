package tsdb

// query.go：历史查询（单一路径 + 服务端确定性网格）。
// 数据源按跨度路由：
//   - ≤ 2d  → samples raw（time_bucket 降密度，桶内取均值）
//   - ≤ 35d → cagg_5m（real-time：自动合并未物化最新数据）
//   - > 35d → cagg_1h
//
// 全部路径使用 time_bucket（固定网格，跨 series 天然对齐）。
// raw 路径不做 gapfill：空桶不产出（桶宽小于采集粒度时自然退化为原始点序列，
// 避免网格里大量无意义 null 点）；前端跨缺口硬连线，缺口无需显式 null 点表达。

import (
	"context"
	"fmt"
	"time"
)

// 查询路由阈值。
const (
	// rawQueryMaxSpan 跨度不超过该值时直接查 raw。
	rawQueryMaxSpan = 48 * time.Hour
	// fiveMinMaxSpan 跨度不超过该值时查 5m 聚合，否则 1h 聚合。
	fiveMinMaxSpan = 35 * 24 * time.Hour
)

// QueryBatch 查询多个 series 在 [from, to] 的历史点（按 span 自动路由数据源）。
// 点数超过 maxPoints 时在 SQL 层按 time_bucket 降密度；缺口产出 Valid=false 的 null 点。
func (s *Store) QueryBatch(ctx context.Context, keys []string, from, to time.Time, maxPoints int) (map[string][]Point, error) {
	if maxPoints <= 0 {
		maxPoints = 600
	}
	span := to.Sub(from)
	bucket := span / time.Duration(maxPoints)
	if bucket <= 0 {
		bucket = time.Millisecond
	}
	switch {
	case span <= rawQueryMaxSpan:
		return s.queryRawBucketed(ctx, keys, from, to, bucket)
	case span <= fiveMinMaxSpan:
		return s.queryCagg(ctx, keys, from, to, bucket, "cagg_5m")
	default:
		return s.queryCagg(ctx, keys, from, to, bucket, "cagg_1h")
	}
}

// queryRawBucketed 查询 raw 并按 bucket 降密度（time_bucket 固定网格，桶内取均值）。
// 桶宽小于采集粒度（5s）时每桶至多一个样本，等价于直接返回原始点；
// 桶内无样本的桶不产出（不做 gapfill 补 null）。
func (s *Store) queryRawBucketed(ctx context.Context, keys []string, from, to time.Time, bucket time.Duration) (map[string][]Point, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT series_key,
		       time_bucket($1::interval, ts) AS b,
		       avg(value) AS v,
		       true AS has_data,
		       NULL::float8 AS lo,
		       NULL::float8 AS hi
		FROM samples
		WHERE series_key = ANY($4) AND ts >= $2::timestamptz AND ts < $3::timestamptz
		GROUP BY series_key, b
		ORDER BY series_key, b
	`, bucket, from, to, keys)
	if err != nil {
		return nil, fmt.Errorf("tsdb: query raw: %w", err)
	}
	return collectPoints(rows)
}

// queryCagg 查询连续聚合并按 bucket 降密度；avg 用 sum/n 加权（5m 层）或直接取 avgv（1h 层）。
func (s *Store) queryCagg(ctx context.Context, keys []string, from, to time.Time, bucket time.Duration, table string) (map[string][]Point, error) {
	// bucket 宽度不大于聚合桶宽时无需二次降密度，直接返回聚合行。
	valueExpr := `sum(sumv) / NULLIF(sum(n), 0)` // 5m 层加权
	if table == "cagg_1h" {
		valueExpr = `avg(avgv)` // 1h 层各桶 n 相同时等价加权；差异极小，简化处理
	}
	sql := fmt.Sprintf(`
		SELECT series_key,
		       time_bucket_gapfill($1::interval, bucket, $2::timestamptz, $3::timestamptz) AS b,
		       %s AS v,
		       COALESCE(bool_or(bucket IS NOT NULL), false) AS has_data,
		       min(minv) AS lo,
		       max(maxv) AS hi
		FROM %s
		WHERE series_key = ANY($4) AND bucket >= $2::timestamptz AND bucket < $3::timestamptz
		GROUP BY series_key, b
		ORDER BY series_key, b
	`, valueExpr, table)
	rows, err := s.pool.Query(ctx, sql, bucket, from, to, keys)
	if err != nil {
		return nil, fmt.Errorf("tsdb: query %s: %w", table, err)
	}
	return collectPoints(rows)
}

// collectPoints 消费统一形状的行集（key, bucket, value, has_data[, lo, hi]）。
// value 为 NULL（gapfill 缺口）时产出 Valid=false 的点。
func collectPoints(rows pgxRows) (map[string][]Point, error) {
	defer rows.Close()
	out := map[string][]Point{}
	for rows.Next() {
		var key string
		var ts time.Time
		var value *float64
		var hasData bool
		var lo, hi *float64
		if err := rows.Scan(&key, &ts, &value, &hasData, &lo, &hi); err != nil {
			return nil, fmt.Errorf("tsdb: scan point row: %w", err)
		}
		if !hasData && value == nil {
			// 纯缺口点：保留时间戳供前端断线渲染。
			out[key] = append(out[key], Point{TS: ts, Valid: false})
			continue
		}
		p := Point{TS: ts, Valid: true}
		if value != nil {
			p.Value = *value
		}
		p.Min, p.Max = lo, hi
		out[key] = append(out[key], p)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("tsdb: iterate point rows: %w", err)
	}
	return out, nil
}

// pgxRows 抽象 pgx.Rows（测试替身用）。
type pgxRows interface {
	Next() bool
	Scan(dest ...any) error
	Err() error
	Close()
}
