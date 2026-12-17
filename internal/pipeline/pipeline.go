// Package pipeline 实现指标处理管道（借鉴 Zabbix preprocessing）：
// 对采集到的原始值依次执行 rate/delta/乘除/表达式等步骤，
// 输出可直接存储与展示的处理后数值。
package pipeline

import (
	"fmt"
	"time"

	"go-mon/internal/domain"
)

// Point 是管道的单次输入。
type Point struct {
	Value  float64
	TS     time.Time
	Macros map[string]string // 实例宏（LLD 发现值），供表达式引用
}

// Step 是管道中的一个处理步骤。返回 ok=false 表示本点跳过
// （如 rate 的首个基准点、断点保护、表达式求值失败）。
type Step interface {
	Apply(p Point) (float64, bool)
}

// Chain 是绑定到一个 series 的步骤链，携带跨采样点的内部状态
// （如上一次计数器值），因此不可在多个 series 间复用。
type Chain struct {
	steps []Step
}

// NewChain 按定义构造步骤链。counterBits 是计数器位宽（32 或 64），
// 由采集端根据 SNMP PDU 类型传入，用于回绕检测；0 表示未知，按 64 处理。
// name 为 series 标识（如 d41/interfaces/ifHCInOctets/7），仅用于尖峰丢弃日志定位。
func NewChain(defs []domain.ProcessingStep, counterBits int, interval time.Duration, name string) (*Chain, error) {
	if counterBits != 32 && counterBits != 64 {
		counterBits = 64
	}
	c := &Chain{}
	for i, def := range defs {
		switch {
		case def.Rate != nil:
			c.steps = append(c.steps, newRateStep(rateModePerSecond, counterBits, interval, def.Rate.Max, name))
		case def.Delta != nil:
			c.steps = append(c.steps, newRateStep(rateModeDelta, counterBits, interval, 0, name))
		case def.Multiply != nil:
			c.steps = append(c.steps, &arithStep{op: arithMultiply, operand: *def.Multiply})
		case def.Divide != nil:
			c.steps = append(c.steps, &arithStep{op: arithDivide, operand: *def.Divide})
		case def.Expr != "":
			prog, err := newExprStep(def.Expr)
			if err != nil {
				return nil, fmt.Errorf("pipeline: step %d expr: %w", i, err)
			}
			c.steps = append(c.steps, prog)
		default:
			return nil, fmt.Errorf("pipeline: step %d is empty", i)
		}
	}
	return c, nil
}

// Apply 依次执行步骤链。任一步骤判定跳过即返回 ok=false。
func (c *Chain) Apply(p Point) (float64, bool) {
	value, ok := p.Value, true
	for _, s := range c.steps {
		value, ok = s.Apply(Point{Value: value, TS: p.TS, Macros: p.Macros})
		if !ok {
			return 0, false
		}
	}
	return value, true
}

// IsEmpty 报告链中是否没有任何步骤。
func (c *Chain) IsEmpty() bool { return len(c.steps) == 0 }
