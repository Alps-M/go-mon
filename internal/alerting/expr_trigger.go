// Package alerting 的触发器表达式引擎（Zabbix style）：
// 引用解析器把 triggerexpr.Ref 解析成数值，注入重写后的表达式交 expr-lang 求值。
//
// 数据源语义：
//   - last({{g.s}})（无参）→ 实时值（current_value，最新采样，未及落库也生效）
//   - last({{g.s}},#N) → 最近第 N 个采样点（tsdb 原样点）
//   - last({{g.s}},5m) → 时间窗内最近一个点
//   - avg/min/max/sum/delta({{g.s}},window) → 原样点统计（桶均会破坏极值，走 tsdb.QueryRaw）
//   - count({{g.s}},window) → 有效样本数（0 个也是已知值 0）
//   - nodata({{g.s}},window) → 窗口无样本=1，有=0（心跳监控）
//   - change({{g.s}}) → 最新两个采样点之差
//   - 时间位移 window:now-1d → 窗口整体向过去平移
//
// Unknown 语义（近似对齐 Zabbix）：任一引用无数据以 NaN 参与（比较恒 false），
// 全部引用无数据时整轮求值视为 unknown——引擎保持事件状态不变，避免误报/误恢复。
package alerting

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/expr-lang/expr"

	"go-mon/internal/storage"
	"go-mon/internal/triggerexpr"
	"go-mon/internal/tsdb"
)

// rawLookbackLimit 是窗口函数 raw 历史回看的上限（tsdb raw 表可查的范围）。
const rawLookbackLimit = 48 * time.Hour

// countParamLookback 是 #N（最近 N 个采样点）的默认回看窗口。
const countParamLookback = 24 * time.Hour

// RefResolver 把表达式引用解析为数值的数据源抽象（测试可替换）。
type RefResolver interface {
	Resolve(ref triggerexpr.Ref) (float64, bool)
}

// roundResolver 是单轮评估（某规则某设备某实例）的引用解析器。
type roundResolver struct {
	e        *Engine
	ctx      context.Context
	now      time.Time
	deviceID int64
	instance string                  // 本轮实例（""=组级 series）
	cvs      []storage.CurrentValue  // 该设备该实例的实时值列表
	pts      map[string][]tsdb.Point // seriesKey|from|to → 原样点缓存
}

func newRoundResolver(e *Engine, ctx context.Context, deviceID int64, instance string, cvs []storage.CurrentValue) *roundResolver {
	return &roundResolver{
		e: e, ctx: ctx, now: time.Now(),
		deviceID: deviceID, instance: instance,
		cvs: cvs, pts: map[string][]tsdb.Point{},
	}
}

// findCV 找引用指向的 series 实时值（group=="" 时按 symbol 匹配）。
func (r *roundResolver) findCV(ref triggerexpr.Ref) (storage.CurrentValue, bool) {
	for _, cv := range r.cvs {
		g, s := splitSeriesCat(cv.SeriesKey)
		if s != ref.Symbol {
			continue
		}
		if ref.Group != "" && g != ref.Group {
			continue
		}
		return cv, true
	}
	return storage.CurrentValue{}, false
}

// splitSeriesCat 解析 d{id}/{group}/{symbol}/{instance} 的 group 与 symbol 段
// （instance 可能含 '/'，用 SplitN 保持余下原样）。
func splitSeriesCat(seriesKey string) (group, symbol string) {
	parts := strings.SplitN(seriesKey, "/", 4)
	if len(parts) < 3 {
		return "", ""
	}
	return parts[1], parts[2]
}

// Resolve 实现引用解析。
func (r *roundResolver) Resolve(ref triggerexpr.Ref) (float64, bool) {
	p := ref.Param
	switch ref.Fn {
	case triggerexpr.FnLast:
		return r.resolveLast(ref)
	case triggerexpr.FnChange:
		return r.resolveChange(ref)
	case triggerexpr.FnNodata:
		v, ok := r.windowPoints(ref, p)
		if !ok {
			return math.NaN(), false
		}
		if len(validPoints(v)) == 0 {
			return 1, true
		}
		return 0, true
	case triggerexpr.FnCount:
		v, ok := r.windowPoints(ref, p)
		if !ok {
			return math.NaN(), false
		}
		return float64(len(validPoints(v))), true
	case triggerexpr.FnAvg, triggerexpr.FnMin, triggerexpr.FnMax, triggerexpr.FnSum, triggerexpr.FnDelta:
		v, ok := r.windowPoints(ref, p)
		if !ok {
			return math.NaN(), false
		}
		agg, ok := aggregate(ref.Fn, validPoints(v))
		return agg, ok
	}
	return math.NaN(), false
}

// resolveLast：无参=实时值；#N=第 N 个最近点；时间窗=窗内最近点。
func (r *roundResolver) resolveLast(ref triggerexpr.Ref) (float64, bool) {
	p := ref.Param
	// 无参：直接用实时值（含轮询中未落库的样本，最及时）。
	if p.Count == 0 && p.Duration == 0 {
		cv, ok := r.findCV(ref)
		if !ok || cv.Value == nil {
			return math.NaN(), false
		}
		return *cv.Value, true
	}
	pts, ok := r.windowPoints(ref, p)
	if !ok || len(validPoints(pts)) == 0 {
		return math.NaN(), false
	}
	vp := validPoints(pts)
	if p.Count > 0 {
		if len(vp) < p.Count {
			return math.NaN(), false // 样本不足按 unknown（近似 Zabbix：未知则状态不变）
		}
		return vp[len(vp)-p.Count].Value, true
	}
	return vp[len(vp)-1].Value, true
}

// resolveChange：最新两个采样点之差（窗内取，缺第二个点按 unknown）。
func (r *roundResolver) resolveChange(ref triggerexpr.Ref) (float64, bool) {
	p := ref.Param
	if p.Duration == 0 && p.Count == 0 {
		// 无参：实时值 vs 最近一个原始点（当前轮）
		cv, ok := r.findCV(ref)
		if !ok || cv.Value == nil {
			return math.NaN(), false
		}
		pts, ok := r.windowPoints(triggerexpr.Ref{Group: ref.Group, Symbol: ref.Symbol, Fn: triggerexpr.FnLast}, triggerexpr.Param{Duration: countParamLookback})
		if !ok || len(validPoints(pts)) == 0 {
			return math.NaN(), false
		}
		vp := validPoints(pts)
		return *cv.Value - vp[len(vp)-1].Value, true
	}
	pts, ok := r.windowPoints(ref, p)
	if !ok {
		return math.NaN(), false
	}
	vp := validPoints(pts)
	if len(vp) < 2 {
		return math.NaN(), false
	}
	return vp[len(vp)-1].Value - vp[len(vp)-2].Value, true
}

// windowPoints 取引用窗口内的原样点（缓存）。
func (r *roundResolver) windowPoints(ref triggerexpr.Ref, p triggerexpr.Param) ([]tsdb.Point, bool) {
	cv, ok := r.findCV(ref)
	if !ok {
		return nil, false
	}
	dur := p.Duration
	switch {
	case p.Count > 0:
		dur = countParamLookback
	case dur == 0:
		dur = countParamLookback // last/change 无参兜底窗口
	}
	to := r.now.Add(-p.Shift)
	from := to.Add(-dur)
	if dur > rawLookbackLimit {
		// 查询超出 raw 表可用粒度时按 unknown 处理（校验层已拦 48h）
		return nil, false
	}
	cacheKey := fmt.Sprintf("%s|%d|%d", cv.SeriesKey, from.Unix(), to.Unix())
	if pts, ok := r.pts[cacheKey]; ok {
		return pts, true
	}
	if r.e.tsdb == nil {
		return nil, false
	}
	pts, err := r.e.tsdb.QueryRaw(r.ctx, cv.SeriesKey, from, to, 6000)
	if err != nil {
		return nil, false
	}
	r.pts[cacheKey] = pts
	return pts, true
}

// validPoints 过滤出有值样本（拷贝返回，不污染缓存切片）。
func validPoints(pts []tsdb.Point) []tsdb.Point {
	out := make([]tsdb.Point, 0, len(pts))
	for _, p := range pts {
		if p.Valid {
			out = append(out, p)
		}
	}
	return out
}

// aggregate 计算统计函数值（输入必须为 windowPoints 全量点；空按 caller 处理）。
func aggregate(fn string, vp []tsdb.Point) (float64, bool) {
	if len(vp) == 0 {
		if fn == triggerexpr.FnDelta {
			return 0, true // 单点/无数据 delta=0（max-min）
		}
		return math.NaN(), false
	}
	switch fn {
	case triggerexpr.FnDelta:
		lo, hi := vp[0].Value, vp[0].Value
		for _, p := range vp {
			if p.Value < lo {
				lo = p.Value
			}
			if p.Value > hi {
				hi = p.Value
			}
		}
		return hi - lo, true
	case triggerexpr.FnMin:
		m := vp[0].Value
		for _, p := range vp {
			if p.Value < m {
				m = p.Value
			}
		}
		return m, true
	case triggerexpr.FnMax:
		m := vp[0].Value
		for _, p := range vp {
			if p.Value > m {
				m = p.Value
			}
		}
		return m, true
	case triggerexpr.FnSum:
		s := 0.0
		for _, p := range vp {
			s += p.Value
		}
		return s, true
	default: // avg
		s := 0.0
		for _, p := range vp {
			s += p.Value
		}
		return s / float64(len(vp)), true
	}
}

// resolveAndEval 求值改写后的表达式：resolver 解析各引用（未知 → NaN 注入），
// 全部引用未知时返回 known=false（调用方保持状态不变）。
func resolveAndEval(refs []triggerexpr.Ref, rewritten string, res RefResolver) (sat bool, val float64, known bool, err error) {
	env := map[string]float64{}
	allUnknown := len(refs) > 0
	for _, ref := range refs {
		v, ok := res.Resolve(ref)
		if !ok {
			v = math.NaN()
		} else {
			allUnknown = false
		}
		env[ref.Var] = v
	}
	program, err := expr.Compile(rewritten, expr.AllowUndefinedVariables(), expr.AsBool())
	if err != nil {
		return false, math.NaN(), false, fmt.Errorf("alerting: compile trigger expr %q: %w", rewritten, err)
	}
	out, err := expr.Run(program, env)
	if err != nil {
		return false, math.NaN(), false, fmt.Errorf("alerting: eval trigger expr: %w", err)
	}
	b, ok := out.(bool)
	if !ok {
		return false, math.NaN(), false, fmt.Errorf("alerting: trigger expr result not bool: %T", out)
	}
	return b, 0, !allUnknown, nil
}
