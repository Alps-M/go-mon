package tsdb

// 历史尖峰修复：剔除 samples 行中的采集错乱点并重算受影响区间的连续聚合。
//
// 背景（见 docs/m6 验收记录）：华为设备 5s 级 GETBULK 采集偶发批量读数错乱，
// 多个无关 series 同一秒拿到几乎相同的巨大速率（单点最高 6600 万，正常 ~1 万），
// 污染 raw 与聚合视图。采集端防御（pipeline.rateStep）上线前的存量数据用本工具修复。
//
// 三阶段判定（均经实测数据验证，与旧 blob 模型时代逻辑一致）：
//  阶段一（孤立尖峰）：单点值 > 30 × 前 5 点中值 + 1e5。覆盖单点跳变与拖尾衰减。
//  另含两条不依赖邻域的基线规则：孤立超高点（>5e6 且 >50×基线）与薄窗豁免兜底
//  （窗口内点数 ≤5 时邻域证据缺失，改用 >1e6 且 >100×基线）。
// 阶段二（漂移型错乱）：同一设备内 ≥2 个不同 series 在 ±3s 窗口内取值几乎相等
//   （相对差 ≤2%）且值 > 1e5 —— 不同接口的入/出速率逐点相同物理上不可能，
//   是批次错乱的铁证；当双方值均 > 1e6 且各超自身非零中值基线 20× 时容差放宽至
//   25%、配对窗口放宽至 8s（GETBULK 批量走列时不同接口 OID 读取可差数秒）。
// 阶段三（平台内部）：错乱形成密集平台段时邻域与跨 series 判定均失效，改按该
//   series 非零中值基线判定：值 > 50×基线且 > 1e7 且相邻（±15s）同超限（持续段）。
// 窗口前 5 个点不参与阶段一判定（邻域不足，保守跳过）。
//
// 数据模型：按 (series, 时间窗) 载入行存点列；剔除后 DELETE 行，并对受影响
// 时间区间调用 refresh_continuous_aggregate 幂等重算 cagg_5m / cagg_1h。
// 窗口内点数较少（默认 3 天）时全载内存可控；已压缩 chunk 的 DELETE 由
// TimescaleDB 自动解压处理。

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// 修复检测参数（语义同旧实现）。
const (
	repairNeighbor      = 5     // 阶段一邻域窗口（前 5 点中值）
	repairRatio         = 30.0  // 阶段一：值 / 邻域中值 上限倍数
	repairFloor         = 1e5   // 绝对底噪：低于该值不做任何判定
	repairIsoFloor      = 5e6   // 孤立超高点下限（约 40Mbps）
	repairIsoRatio      = 50.0  // 孤立超高点：值 / 非零中值基线下限倍数
	repairThinFloor     = 1e6   // 薄窗下限：窗口内点数 ≤ 邻域窗口时的兜底
	repairThinRatio     = 100.0 // 薄窗：值 / 非零中值基线下限倍数
	repairTimeWin       = 3     // 阶段二：跨 series 同值判定的秒窗口
	repairCoherentWin   = 8     // 相干段配对窗口：GETBULK 走列时不同接口读取可差数秒
	repairNearRatio     = 0.02  // 阶段二：跨 series 值相对差容差
	repairCoherentFloor = 1e6   // 相干段下限：双方 series 均超此值才启用宽容差
	repairCoherentRatio = 0.25  // 相干段：跨 series 相对差容差
	repairCoherentGuard = 20.0  // 相干段守卫：双方值均须 > 20× 各自非零中值基线
	repairBaseRatio     = 50.0  // 阶段三：值 / 非零中值基线下限倍数
	repairPlateauFloor  = 1e7   // 阶段三绝对下限（约 80Mbps）
	repairPlateauGap    = 15    // 阶段三持续段相邻点的最大间隔（秒）
	repairSampleCap     = 200   // 报告保留的明细条数上限
)

// SpikeSample 是一条被剔除点的明细。
type SpikeSample struct {
	SeriesKey string
	TS        time.Time
	Value     float64
}

// SpikeReport 汇总修复结果。
type SpikeReport struct {
	DryRun         bool
	WindowsScanned int
	RowsScanned    int
	PointsRemoved  int
	SeriesAffected int
	Refreshed      int // refresh_continuous_aggregate 次数（5m + 1h 两个聚合各自累计）
	Samples        []SpikeSample
}

// rpoint 是扫描窗口内的一个数据点（Unix 秒时间戳便于窗口算术）。
type rpoint struct {
	off int64 // 相对窗口起点的秒偏移（判定逻辑沿用偏移算术）
	ts  int64 // 绝对 Unix 秒
	v   float64
}

// rseries 是一个 series 在扫描窗口内的点列（按 off 升序）。
type rseries struct {
	key string
	pts []rpoint
}

// RepairSpikes 扫描 [since, until) 区间（按 windowDays 分窗），按三阶段规则剔除
// 错乱点并重算受影响区间的聚合。dryRun=true 时只报告不写库。
func RepairSpikes(ctx context.Context, pool *pgxpool.Pool, dryRun bool, since, until time.Time, windowDays int) (*SpikeReport, error) {
	rep := &SpikeReport{DryRun: dryRun}
	if windowDays <= 0 {
		windowDays = 3
	}
	if until.IsZero() {
		if err := pool.QueryRow(ctx, `SELECT max(ts) FROM samples`).Scan(&until); err != nil {
			return nil, fmt.Errorf("tsdb: repair read max ts: %w", err)
		}
	}
	if since.IsZero() {
		if err := pool.QueryRow(ctx, `SELECT min(ts) FROM samples`).Scan(&since); err != nil {
			return nil, fmt.Errorf("tsdb: repair read min ts: %w", err)
		}
	}
	if since.IsZero() || until.IsZero() || !since.Before(until) {
		return rep, nil // 无数据
	}

	for win := since; win.Before(until); win = win.AddDate(0, 0, windowDays) {
		winEnd := win.AddDate(0, 0, windowDays)
		if winEnd.After(until) {
			winEnd = until
		}
		removed, err := repairWindow(ctx, pool, rep, win, winEnd)
		if err != nil {
			return nil, err
		}
		rep.WindowsScanned++
		// 受影响区间重算聚合（DryRun 不写库）。
		if !dryRun && removed > 0 {
			if err := refreshAffected(ctx, pool, rep, win, winEnd); err != nil {
				return nil, err
			}
		}
	}
	return rep, nil
}

// repairWindow 扫描单窗 [from, to)：载入点列 → 三阶段判定 → 删除错乱行。
// 返回受影响 series 数（供聚合重算触发判断）。
func repairWindow(ctx context.Context, pool *pgxpool.Pool, rep *SpikeReport, from, to time.Time) (int, error) {
	rows, err := pool.Query(ctx, `
		SELECT series_key, ts, value FROM samples
		WHERE ts >= $1 AND ts < $2
		ORDER BY series_key, ts
	`, from, to)
	if err != nil {
		return 0, fmt.Errorf("tsdb: repair scan: %w", err)
	}
	seriesList := make([]rseries, 0, 64)
	base := int64(from.Unix())
	for rows.Next() {
		var key string
		var ts time.Time
		var value float64
		if err := rows.Scan(&key, &ts, &value); err != nil {
			rows.Close()
			return 0, fmt.Errorf("tsdb: repair scan row: %w", err)
		}
		rep.RowsScanned++
		off := ts.Unix() - base
		if n := len(seriesList); n > 0 && seriesList[n-1].key == key {
			seriesList[n-1].pts = append(seriesList[n-1].pts, rpoint{off: off, ts: ts.Unix(), v: value})
			continue
		}
		seriesList = append(seriesList, rseries{key: key, pts: []rpoint{{off: off, ts: ts.Unix(), v: value}}})
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("tsdb: repair iterate: %w", err)
	}

	// series 非零值中值基线（各阶段共用）：突发型接口大量零值会拉低 P25、
	// 错乱段会抬高全体中值，非零中值才是活跃流量典型水平。
	baselines := make(map[string]float64, len(seriesList))
	for _, s := range seriesList {
		vals := make([]float64, 0, len(s.pts))
		for _, p := range s.pts {
			if p.v > 0 {
				vals = append(vals, p.v)
			}
		}
		sort.Float64s(vals)
		if len(vals) > 0 {
			baselines[s.key] = vals[len(vals)/2]
		}
	}

	// drops[key][ts] = true：全部阶段合并的删除集。
	drops := map[string]map[int64]bool{}
	mark := func(key string, p rpoint) {
		if drops[key] == nil {
			drops[key] = map[int64]bool{}
		}
		if drops[key][p.ts] {
			return
		}
		drops[key][p.ts] = true
		rep.PointsRemoved++
		if len(rep.Samples) < repairSampleCap {
			rep.Samples = append(rep.Samples, SpikeSample{SeriesKey: key, TS: time.Unix(p.ts, 0), Value: p.v})
		}
	}

	// 阶段一：孤立尖峰（邻域中值比例，仅 i≥repairNeighbor）+ 两条不依赖邻域的基线规则。
	for _, s := range seriesList {
		b := baselines[s.key]
		thinned := len(s.pts) <= repairNeighbor
		for i := 0; i < len(s.pts); i++ {
			p := s.pts[i]
			if b > 0 && p.v > repairIsoFloor && p.v > repairIsoRatio*b {
				mark(s.key, p)
				continue
			}
			if thinned && b > 0 && p.v > repairThinFloor && p.v > repairThinRatio*b {
				mark(s.key, p)
				continue
			}
			if i >= repairNeighbor && isSpike(s.pts[i-repairNeighbor:i], p.v) {
				mark(s.key, p)
			}
		}
	}

	// 阶段二：跨 series 同秒近值（漂移型错乱的铁证）。
	// 按 (设备前缀, 自然日) 分组；组内点按 off 排序后滑动配对窗口两两比较。
	type gpoint struct {
		key string
		p   rpoint
	}
	type rgroup struct {
		keys map[string]bool
		pts  []gpoint
	}
	groups := map[string]*rgroup{}
	for _, s := range seriesList {
		for _, p := range s.pts {
			if p.v <= repairFloor {
				continue
			}
			day := p.ts / 86400
			gkey := strings.SplitN(s.key, "/", 2)[0] + "|" + strconv.FormatInt(day, 10)
			g := groups[gkey]
			if g == nil {
				g = &rgroup{keys: map[string]bool{}}
				groups[gkey] = g
			}
			g.keys[s.key] = true
			g.pts = append(g.pts, gpoint{key: s.key, p: p})
		}
	}
	for _, g := range groups {
		if len(g.keys) < 2 {
			continue
		}
		sort.Slice(g.pts, func(i, j int) bool { return g.pts[i].p.off < g.pts[j].p.off })
		for i := 0; i < len(g.pts); i++ {
			for j := i + 1; j < len(g.pts) && g.pts[j].p.off-g.pts[i].p.off <= repairCoherentWin; j++ {
				a, bpt := g.pts[i], g.pts[j]
				if a.key == bpt.key {
					continue
				}
				hi := a.p.v
				if bpt.p.v > hi {
					hi = bpt.p.v
				}
				ba, bb := baselines[a.key], baselines[bpt.key]
				coherent := a.p.v > repairCoherentFloor && bpt.p.v > repairCoherentFloor &&
					a.p.v > repairCoherentGuard*ba && bpt.p.v > repairCoherentGuard*bb
				gap := g.pts[j].p.off - g.pts[i].p.off
				var tol float64
				switch {
				case gap <= repairTimeWin:
					if coherent {
						tol = repairCoherentRatio
					} else {
						tol = repairNearRatio
					}
				case coherent:
					tol = repairCoherentRatio
				default:
					continue
				}
				if (a.p.v-bpt.p.v) <= tol*hi && (bpt.p.v-a.p.v) <= tol*hi {
					mark(a.key, a.p)
					mark(bpt.key, bpt.p)
				}
			}
		}
	}

	// 阶段三：平台内部（密集错乱段被剔除边缘后，内部点邻域同样被污染）。
	for _, s := range seriesList {
		b := baselines[s.key]
		if b <= 0 {
			continue
		}
		elevated := make([]bool, len(s.pts))
		for i, p := range s.pts {
			elevated[i] = p.v > repairPlateauFloor && p.v > repairBaseRatio*b
		}
		for i, p := range s.pts {
			if drops[s.key] != nil && drops[s.key][p.ts] {
				continue
			}
			if !elevated[i] {
				continue
			}
			adj := i > 0 && elevated[i-1] && p.off-s.pts[i-1].off <= repairPlateauGap
			if !adj && i+1 < len(s.pts) && elevated[i+1] && s.pts[i+1].off-p.off <= repairPlateauGap {
				adj = true
			}
			if adj {
				mark(s.key, p)
			}
		}
	}

	// 删除错乱行。
	affected := map[string]bool{}
	for key, tsSet := range drops {
		if len(tsSet) == 0 {
			continue
		}
		affected[key] = true
		if rep.DryRun {
			continue
		}
		tsList := make([]int64, 0, len(tsSet))
		for ts := range tsSet {
			tsList = append(tsList, ts)
		}
		if _, err := pool.Exec(ctx, `
			DELETE FROM samples WHERE series_key = $1 AND ts = ANY($2::timestamptz[])
		`, key, toTimestamps(tsList)); err != nil {
			return 0, fmt.Errorf("tsdb: repair delete %s: %w", key, err)
		}
	}
	rep.SeriesAffected += len(affected)
	return len(affected), nil
}

// refreshAffected 对受影响窗口重算两级连续聚合（幂等）。
// refresh 按全 series 重算窗口；窗口默认 3 天，重算成本可控，
// 直接覆盖整窗避免「从 200 条明细推导范围」的漏算缺陷。
func refreshAffected(ctx context.Context, pool *pgxpool.Pool, rep *SpikeReport, winFrom, winTo time.Time) error {
	if !winFrom.Before(winTo) {
		return nil
	}
	for _, mv := range []string{"cagg_5m", "cagg_1h"} {
		if _, err := pool.Exec(ctx,
			`CALL refresh_continuous_aggregate($1, $2, $3)`,
			mv, winFrom, winTo); err != nil {
			return fmt.Errorf("tsdb: repair refresh %s: %w", mv, err)
		}
		rep.Refreshed++
	}
	return nil
}

// toTimestamps 把 Unix 秒列表转为 pgx 可扫描的 timestamptz 数组。
func toTimestamps(secs []int64) []time.Time {
	out := make([]time.Time, 0, len(secs))
	for _, s := range secs {
		out = append(out, time.Unix(s, 0))
	}
	return out
}

// isSpike 判定 value 相对邻域（前 n 个点）是否为孤立尖峰。
func isSpike(neighbors []rpoint, value float64) bool {
	if len(neighbors) == 0 || value <= repairFloor {
		return false
	}
	vals := make([]float64, len(neighbors))
	for i, p := range neighbors {
		vals[i] = p.v
	}
	sort.Float64s(vals)
	med := vals[len(vals)/2]
	if len(vals)%2 == 0 {
		med = (vals[len(vals)/2-1] + vals[len(vals)/2]) / 2
	}
	return value > repairRatio*med+repairFloor
}
