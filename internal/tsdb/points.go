package tsdb

// points.go：触发器表达式函数（avg/min/max/…/last #N）用的原样点级查询。
// 语义要求逐采样点精度，不复用 QueryBatch 的 time_bucket 网格
//（网格把多样本并成单点均值，会破坏 min/max/last(#N) 的准确值）。

import (
	"context"
	"fmt"
	"time"
)

// QueryRaw 查询单个 series 在 [from, to] 的原始采样点（按时间升序），最多 maxRows 行。
// 与 QueryBatch 不同：不做桶聚合、不补 null 点；样本超限时保留最新的行。
func (s *Store) QueryRaw(ctx context.Context, key string, from, to time.Time, maxRows int) ([]Point, error) {
	if maxRows <= 0 || maxRows > 6000 {
		maxRows = 6000
	}
	rows, err := s.pool.Query(ctx, `
		SELECT ts, value, true::bool
		FROM samples
		WHERE series_key = $1 AND ts >= $2::timestamptz AND ts < $3::timestamptz
		ORDER BY ts DESC
		LIMIT $4
	`, key, from, to, maxRows)
	if err != nil {
		return nil, fmt.Errorf("tsdb: query raw points: %w", err)
	}
	out := []Point{}
	for rows.Next() {
		var p Point
		if err := rows.Scan(&p.TS, &p.Value, &p.Valid); err != nil {
			rows.Close()
			return nil, fmt.Errorf("tsdb: scan raw point: %w", err)
		}
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	// DESC 读取后反转成升序，调用方按时间顺序做统计。
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out, nil
}
