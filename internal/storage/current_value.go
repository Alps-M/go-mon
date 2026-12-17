package storage

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"go-mon/internal/domain"
)

// sanitizePgString 清理 PostgreSQL 拒绝存储的字符：
//   - U+0000（NUL）：text 列无法存储，jsonb 报 22P05（unsupported Unicode escape
//     sequence）——且一批 upsert 中一条坏值会拖垮同设备整批样本/实例入库；
//     典型来源是 OctetString 型发现列（如 AP 的 MAC 地址 Hex-STRING）的二进制
//     字节直接进入 labels；
//   - 无效 UTF-8 序列：strings.Map 会将非法字节替换为 U+FFFD。
func sanitizePgString(s string) string {
	if !strings.Contains(s, "\x00") && utf8.ValidString(s) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if r == 0 {
			return -1 // 删除 NUL
		}
		return r
	}, s)
}

// CurrentValue 是一个 series 的最新样本（含文本形态）。
type CurrentValue struct {
	SeriesKey string            `json:"series_key"`
	DeviceID  int64             `json:"device_id"`
	Value     *float64          `json:"value"`
	TextValue string            `json:"text_value"`
	Labels    map[string]string `json:"labels"`
	TS        time.Time         `json:"ts"`
}

// UpsertCurrentValues 批量刷新 series 最新值（实时通道持久化）。
func (s *Store) UpsertCurrentValues(ctx context.Context, deviceID int64, samples []domain.Sample) error {
	if len(samples) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, sm := range samples {
		// 清洗设备侧原始字符串：OctetString 二进制可能携带 NUL/非法 UTF-8，
		// 不清洗会导致 jsonb 22P05 且同设备整批样本入库失败。
		for k, v := range sm.Labels {
			sm.Labels[k] = sanitizePgString(v)
		}
		labels, err := json.Marshal(sm.Labels)
		if err != nil {
			return fmt.Errorf("storage: encode sample labels: %w", err)
		}
		var value *float64
		if sm.Kind == domain.SampleNumeric {
			value = &sm.Value
		}
		// textValue 同时承载文本样本与枚举的文本标签（如 ifOperStatus → up）。
		textValue := sanitizePgString(sm.TextValue)
		seriesKey := sanitizePgString(sm.SeriesKey)
		b.Queue(`
			INSERT INTO current_value (series_key, device_id, value, text_value, labels, ts)
			VALUES ($1, $2, $3, $4, $5, $6)
			ON CONFLICT (series_key) DO UPDATE
			SET device_id = EXCLUDED.device_id, value = EXCLUDED.value,
			    text_value = EXCLUDED.text_value, labels = EXCLUDED.labels, ts = EXCLUDED.ts
		`, seriesKey, deviceID, value, textValue, labels, sm.TS)
	}
	if err := s.pool.SendBatch(ctx, b).Close(); err != nil {
		// 批量失败降级逐条重放：一条坏数据（未知编码形态、超长串等）不再拖垮
		// 同设备整批样本，健康 series 照常入库；坏行记日志跳过。
		slog.Warn("storage: batch upsert current values failed, fallback per-row",
			"device", deviceID, "rows", len(samples), "err", err)
		for i, sm := range samples {
			if _, err := s.pool.Exec(ctx, `
				INSERT INTO current_value (series_key, device_id, value, text_value, labels, ts)
				VALUES ($1, $2, $3, $4, $5, $6)
				ON CONFLICT (series_key) DO UPDATE
				SET device_id = EXCLUDED.device_id, value = EXCLUDED.value,
				    text_value = EXCLUDED.text_value, labels = EXCLUDED.labels, ts = EXCLUDED.ts
			`, sm.SeriesKey, deviceID, valueOf(sm), sanitizePgString(sm.TextValue), mustMarshalLabels(sm.Labels), sm.TS); err != nil {
				slog.Warn("storage: skip bad current value row",
					"device", deviceID, "row", i, "series", sm.SeriesKey, "err", err)
			}
		}
	}
	return nil
}

// valueOf 取样本数值指针（Numeric 才有值）。
func valueOf(sm domain.Sample) *float64 {
	if sm.Kind == domain.SampleNumeric {
		return &sm.Value
	}
	return nil
}

// mustMarshalLabels 序列化标签，失败返回空 JSON 对象（降级路径不因编码中断）。
func mustMarshalLabels(m map[string]string) []byte {
	b, err := json.Marshal(m)
	if err != nil {
		return []byte(`{}`)
	}
	return b
}

// ListCurrentValues 返回设备当前全部 series 及最新值。
// 行集合与标签以 instances 表（LLD 权威发现集合）为锚：
//   - 组级 series（无实例段，3 段以内）原样返回；
//   - 带实例段的 series 仅当该 (设备, 组, 实例键) 仍在发现集合中才返回——
//     防止 ifIndex 复用场景下出现幽灵行：实例（如 Vlanif100）已从设备消失、
//     索引被新接口（Cellular0/0）复用且新接口采集持续失败时，旧缓存行的
//     旧标签永不刷新，会以已删除接口的名义出现在接口总览且无法被过滤器去除；
//   - 标签优先取 instances.labels（发现时写入、始终最新），回退缓存行标签。
func (s *Store) ListCurrentValues(ctx context.Context, deviceID int64) ([]CurrentValue, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT cv.series_key, cv.device_id, cv.value, COALESCE(cv.text_value, '') AS text_value,
		       COALESCE(i.labels, cv.labels), cv.ts
		FROM current_value cv
		LEFT JOIN instances i
		  ON  i.device_id = cv.device_id
		  AND i.group_name = split_part(cv.series_key, '/', 2)
		  AND i.key = CASE
		        WHEN array_length(string_to_array(cv.series_key, '/'), 1) > 3
		        THEN regexp_replace(cv.series_key, '^[^/]+/[^/]+/[^/]+/', '')
		        ELSE NULL END
		WHERE cv.device_id = $1
		  AND (
		    array_length(string_to_array(cv.series_key, '/'), 1) < 4
		    OR i.id IS NOT NULL
		  )
		ORDER BY cv.series_key
	`, deviceID)
	if err != nil {
		return nil, fmt.Errorf("storage: list current values: %w", err)
	}
	defer rows.Close()

	var out []CurrentValue
	for rows.Next() {
		var cv CurrentValue
		var labels []byte
		if err := rows.Scan(&cv.SeriesKey, &cv.DeviceID, &cv.Value, &cv.TextValue, &labels, &cv.TS); err != nil {
			return nil, fmt.Errorf("storage: scan current value: %w", err)
		}
		if err := json.Unmarshal(labels, &cv.Labels); err != nil {
			return nil, fmt.Errorf("storage: decode sample labels: %w", err)
		}
		out = append(out, cv)
	}
	return out, rows.Err()
}

// LatestFilter 是最新数据页（跨设备）的过滤条件：空切片/空串表示不过滤。
type LatestFilter struct {
	DeviceIDs []int64
	Groups    []string
	Q         string // series_key 子串模糊匹配
	StaleMin  int    // 仅保留最近 N 分钟内有更新的行（0 = 不过滤）
	Limit     int
}

// LatestValue 是最新数据页的一行：series 最新值 + 设备名。
type LatestValue struct {
	CurrentValue
	DeviceName string `json:"device_name"`
}

// ListLatestValues 跨设备查询最新采集值（最新数据页）。
// 复用 ListCurrentValues 的 instances 防幽灵行 JOIN（带实例段的 series
// 仅当该实例仍在 LLD 发现集合中才返回），JOIN devices 补充设备名用于分组展示。
func (s *Store) ListLatestValues(ctx context.Context, f LatestFilter) ([]LatestValue, error) {
	if f.Limit <= 0 {
		f.Limit = 2000
	}
	rows, err := s.pool.Query(ctx, `
		SELECT cv.series_key, cv.device_id, cv.value, COALESCE(cv.text_value, '') AS text_value,
		       COALESCE(i.labels, cv.labels), cv.ts, d.name
		FROM current_value cv
		JOIN devices d ON d.id = cv.device_id
		LEFT JOIN instances i
		  ON  i.device_id = cv.device_id
		  AND i.group_name = split_part(cv.series_key, '/', 2)
		  AND i.key = CASE
		        WHEN array_length(string_to_array(cv.series_key, '/'), 1) > 3
		        THEN regexp_replace(cv.series_key, '^[^/]+/[^/]+/[^/]+/', '')
		        ELSE NULL END
		WHERE (cardinality($1::bigint[]) = 0 OR cv.device_id = ANY($1))
		  AND (cardinality($2::text[]) = 0 OR split_part(cv.series_key, '/', 2) = ANY($2))
		  AND ($3 = '' OR cv.series_key ILIKE '%' || $3 || '%')
		  AND ($4 <= 0 OR cv.ts > now() - make_interval(mins => $4::int))
		  AND (array_length(string_to_array(cv.series_key, '/'), 1) < 4 OR i.id IS NOT NULL)
		ORDER BY d.name, cv.series_key
		LIMIT $5
	`, f.DeviceIDs, f.Groups, f.Q, f.StaleMin, f.Limit)
	if err != nil {
		return nil, fmt.Errorf("storage: list latest values: %w", err)
	}
	defer rows.Close()

	var out []LatestValue
	for rows.Next() {
		var lv LatestValue
		var labels []byte
		if err := rows.Scan(&lv.SeriesKey, &lv.DeviceID, &lv.Value, &lv.TextValue, &labels, &lv.TS, &lv.DeviceName); err != nil {
			return nil, fmt.Errorf("storage: scan latest value: %w", err)
		}
		if err := json.Unmarshal(labels, &lv.Labels); err != nil {
			return nil, fmt.Errorf("storage: decode sample labels: %w", err)
		}
		out = append(out, lv)
	}
	return out, rows.Err()
}

// ListLatestGroups 返回 current_value 中现存的指标组名（最新数据页过滤下拉选项）。
// deviceIDs 非空时仅返回这些设备拥有的指标组（级联过滤：选了设备 → 组随设备收窄）。
func (s *Store) ListLatestGroups(ctx context.Context, deviceIDs []int64) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT split_part(series_key, '/', 2) AS grp
		FROM current_value
		WHERE (cardinality($1::bigint[]) = 0 OR device_id = ANY($1))
		ORDER BY grp
	`, deviceIDs)
	if err != nil {
		return nil, fmt.Errorf("storage: list latest groups: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var g string
		if err := rows.Scan(&g); err != nil {
			return nil, fmt.Errorf("storage: scan latest group: %w", err)
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// DeleteDeviceSeries 清理设备的实时值记录（设备删除时调用）。
func (s *Store) DeleteDeviceSeries(ctx context.Context, deviceID int64) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM current_value WHERE device_id = $1`, deviceID)
	if err != nil {
		return fmt.Errorf("storage: delete device series: %w", err)
	}
	return nil
}
