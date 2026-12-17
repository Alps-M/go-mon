package pipeline

import (
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/expr-lang/expr"
	"github.com/expr-lang/expr/vm"
)

// macroPrefix 是表达式中实例宏的环境变量前缀：
// 模板写 {ifhighspeed}，编译后引用环境变量 m_ifhighspeed。
const macroPrefix = "m_"

// exprStep 用 expr-lang/expr 对数值做表达式计算（如端口利用率），
// 可通过 {macro} 引用实例宏。宏值无法解析为数字时本点跳过。
type exprStep struct {
	program *vm.Program
}

// newExprStep 编译表达式。{macro} 会被改写为合法标识符 m_macro。
// AllowUndefinedVariables 允许宏变量缺失：求值阶段缺失宏会报错并跳过该点。
func newExprStep(source string) (*exprStep, error) {
	rewritten := rewriteMacros(source)
	program, err := expr.Compile(rewritten,
		expr.Env(map[string]any{"value": float64(0)}),
		expr.AllowUndefinedVariables(),
		expr.AsFloat64(),
	)
	if err != nil {
		return nil, fmt.Errorf("compile %q: %w", source, err)
	}
	return &exprStep{program: program}, nil
}

// rewriteMacros 将 {name} 与 {$NAME} 形式的宏引用改写为 m_name/m_NAME 标识符。
// {$NAME}（Zabbix 全局宏风格）剥离 $ 后同样映射到 m_ 前缀环境变量；
// 全局宏在 runner 合并进 Point.Macros 后与实例宏引用方式一致。
func rewriteMacros(source string) string {
	var b strings.Builder
	for i := 0; i < len(source); i++ {
		if source[i] == '{' {
			if end := strings.IndexByte(source[i:], '}'); end > 0 {
				macro := source[i+1 : i+end]
				macro = strings.TrimPrefix(macro, "$") // {$NAME} → m_NAME
				b.WriteString(macroPrefix + macro)
				i += end
				continue
			}
		}
		b.WriteByte(source[i])
	}
	return b.String()
}

// Apply 执行表达式。环境提供 value 与全部可数值化的宏；
// 求值失败或结果非有限值（除零产生 Inf/NaN）时跳过该点。
func (s *exprStep) Apply(p Point) (float64, bool) {
	env := map[string]any{"value": p.Value}
	for k, v := range p.Macros {
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			env[macroPrefix+k] = f
		}
	}
	out, err := vm.Run(s.program, env)
	if err != nil {
		return 0, false
	}
	value, ok := out.(float64)
	if !ok || math.IsNaN(value) || math.IsInf(value, 0) {
		return 0, false
	}
	return value, true
}
