package pipeline

import (
	"log"
	"math"
	"time"
)

// rateMode 区分速率与增量两种计数器处理方式。
type rateMode int

const (
	rateModePerSecond rateMode = iota
	rateModeDelta
)

// 尖峰防御阈值：实测华为设备 5s 级 GETBULK 采集偶发批量读数错乱
// （多个无关 series 同一秒拿到几乎相同的巨大速率，见 docs/m6 验收记录），
// 特征为单次增量远超前次有效增量且超过绝对底噪。真实流量突增
// （如带宽 10%→100%）约 10 倍以内，不会触发；静默接口首次突发
// 会被丢弃一个采样点并重建基线，代价可接受。
const (
	spikeRatio = 20.0 // 当前增量 / 前次有效增量 的上限倍数
	spikeFloor = 1e6  // 绝对底噪：增量小于该值不做比例判定（静默接口前值≈0）
)

// rateStep 将单调计数器转换为速率或周期增量，处理计数器回绕与采样断点。
type rateStep struct {
	mode      rateMode
	wrapMax   float64       // 计数器回绕上限：2^32 或 2^64
	interval  time.Duration // 正常采样周期，用于断点判定
	maxRate   float64       // 显式速率/增量上限（模板 rate.max），0 表示不限制
	name      string        // series 标识，供丢弃日志定位
	lastValue float64
	lastTS    time.Time
	hasPrev   bool
	hasDiff   bool
	prevDiff  float64
}

func newRateStep(mode rateMode, counterBits int, interval time.Duration, maxRate float64, name string) *rateStep {
	wrapMax := math.Pow(2, float64(counterBits))
	return &rateStep{mode: mode, wrapMax: wrapMax, interval: interval, maxRate: maxRate, name: name}
}

// dropAndReset 丢弃本点并重置基线：下一个点仅重建基准，形成约一个周期的缺口，
// 避免坏读数污染后续差分。
func (s *rateStep) dropAndReset(p Point, reason string) {
	log.Printf("pipeline: spike dropped (%s) series=%s ts=%s value=%.6g",
		reason, s.name, p.TS.Format(time.RFC3339), p.Value)
	s.resetBase()
}

// resetBase 清空基线与差分状态：下一个点仅重建基准（返回 skip）。
func (s *rateStep) resetBase() {
	s.hasPrev = false
	s.hasDiff = false
	s.prevDiff = 0
}

// Apply 的跳过规则：
//  1. 首个点只建立基准；
//  2. 时间戳非递增时丢弃（乱序/重复轮询）；
//  3. 距上一点超过 2 倍正常周期视为断点（设备断线、agent 重启），
//     该点不计值，仅重建基准——避免把缺口当作超大增量；
//  4. 值回退视为计数器回绕，按位宽补足一次；多次回绕无法恢复，丢弃；
//     回绕产生的巨量增量真实有效，豁免尖峰防御；
//  5. 单次增量远超前次有效增量且超过绝对底噪 → 判为采集读数错乱，
//     丢弃并重置基线；
//  6. 配置了 max 时，超过上限的速率/增量视为坏读数，丢弃并重置基线。
func (s *rateStep) Apply(p Point) (float64, bool) {
	if !s.hasPrev {
		s.hasPrev, s.lastValue, s.lastTS = true, p.Value, p.TS
		return 0, false
	}
	dt := p.TS.Sub(s.lastTS)
	if dt <= 0 {
		return 0, false
	}
	if s.interval > 0 && dt > 2*s.interval {
		// 断点（设备断线、agent 重启）：本点不计值，重建基准并清差分状态。
		s.hasDiff, s.prevDiff = false, 0
		s.lastValue, s.lastTS = p.Value, p.TS
		return 0, false
	}

	diff := p.Value - s.lastValue
	wrapped := false
	if diff < 0 {
		diff = s.wrapMax - s.lastValue + p.Value
		if diff < 0 {
			// 采样间隔内回绕超过一次，无法恢复真实增量。
			s.lastValue, s.lastTS = p.Value, p.TS
			return 0, false
		}
		wrapped = true
	}

	// 尖峰防御：增量异常放大且超底噪（回绕点豁免）。
	if !wrapped && s.hasDiff && diff > spikeFloor && diff > spikeRatio*s.prevDiff {
		s.dropAndReset(p, "statistical spike")
		return 0, false
	}
	s.lastValue, s.lastTS = p.Value, p.TS
	s.prevDiff, s.hasDiff = diff, true

	if s.mode == rateModeDelta {
		if s.maxRate > 0 && diff > s.maxRate {
			s.dropAndReset(p, "exceeds configured max (delta)")
			return 0, false
		}
		return diff, true
	}
	rate := diff / dt.Seconds()
	if s.maxRate > 0 && rate > s.maxRate {
		s.dropAndReset(p, "exceeds configured max (rate)")
		return 0, false
	}
	return rate, true
}

// arithOp 区分乘除两种常数运算。
type arithOp int

const (
	arithMultiply arithOp = iota
	arithDivide
)

// arithStep 执行常数乘除（如 octets → bits、原始值 → 百分比）。
type arithStep struct {
	op      arithOp
	operand float64
}

func (s *arithStep) Apply(p Point) (float64, bool) {
	if s.operand == 0 {
		return 0, false
	}
	switch s.op {
	case arithMultiply:
		return p.Value * s.operand, true
	case arithDivide:
		return p.Value / s.operand, true
	default:
		return 0, false
	}
}
