// Package triggerexpr 实现 Zabbix 风格触发器表达式的静态解析层。
// 语法对齐 Zabbix trigger expression：
//
//		function({{GROUP.SYMBOL}}[,parameter]) <operator> <operand>
//
//	  - 历史函数：last / avg / min / max / sum / delta / count / nodata / change
//	  - {{GROUP.SYMBOL}} 是被监控指标（对应 Zabbix 的 /host/key），
//	    mutatis mutandis 支持 {$MACRO} 全局宏（展开语义由调用方负责）
//	  - 参数：时间窗（5m / 300）或采样数（#5，最近 N 个采样点），
//	    可带时间位移（5m:now-1d 表示"1 天前的 5 分钟窗口"）
//	  - 常量支持 Zabbix 数值后缀：K/M/G/T（1024 进制内存后缀）与 s/m/h/d/w（时间后缀）
//	  - 运算符：> >= < <= = <> and or not（Zabbix 全集，重写为 expr-lang 语法求值）
//
// Analyze 产出两类可求值形式：引用列表（由引擎按 series 解析为数值）与
// expr-lang 可求值表达式（__zN 变量注入）。模板保存校验与告警引擎共用本包，
// 保证"能保存的表达式必能求值"。
package triggerexpr

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/expr-lang/expr"
)

// 支持的历史函数（对齐 Zabbix 精选子集：数值/统计/心跳/变化量）。
const (
	FnLast   = "last"
	FnAvg    = "avg"
	FnMin    = "min"
	FnMax    = "max"
	FnSum    = "sum"
	FnCount  = "count"
	FnDelta  = "delta"
	FnNodata = "nodata"
	FnChange = "change"
)

// IsFn 判断是否受支持的历史函数名。
func IsFn(name string) bool {
	switch name {
	case FnLast, FnAvg, FnMin, FnMax, FnSum, FnCount, FnDelta, FnNodata, FnChange:
		return true
	}
	return false
}

// fnNeedsParam 返回函数是否要求参数：
// last/change 参数可选（缺省=最近一个采样点）；其余必须带窗口参数。
func fnNeedsParam(fn string) bool {
	return fn != FnLast && fn != FnChange
}

// 函数调用：fn({{GROUP.SYMBOL}}[,param]) —— 参数不含括号（历史函数不支持内嵌表达式）。
var fnCallRe = regexp.MustCompile(`\b(last|avg|min|max|sum|count|delta|nodata|change)\(\s*(\{\{[^{}]+\}\})\s*(?:,\s*([^()]*?)\s*)?\)`)

var macroRe = regexp.MustCompile(`\{\{[^{}]+\}\}`)

var globalMacroRe = regexp.MustCompile(`\{\$[A-Za-z][A-Za-z0-9_.]*\}`)

// {{GROUP.SYMBOL}} 全形占位。
var qualifiedRe = regexp.MustCompile(`^\{\{([A-Za-z0-9_-]+)\.([A-Za-z0-9_]+)\}\}$`)

// 时间窗 + 位移：如 "5m"、"300"、"#5"、"5m:now-1d"、"#10:now-1h"。
var durUnitRe = regexp.MustCompile(`(\d+)([smhdw])`)

// 数值常量的内存/时间后缀（K/M/G/T 大小写敏感，时间后缀小写）。
// Go regexp 无环视断言，前后边界在改写函数内手工校验。
var memSuffixRe = regexp.MustCompile(`(\d+(?:\.\d+)?)([KMGTPE])`)
var timeSuffixRe = regexp.MustCompile(`(\d+(?:\.\d+)?)([smhdw])`)

// ---------------------------------------------------------------------------
// 参数
// ---------------------------------------------------------------------------

// Param 是解析后的函数窗口参数。
// Count=#N（最近 N 个采样点）；Duration=时间窗（如 5m）；Shift=时间位移（now-Nx 的绝对值）。
// 二者可为零：情绪上 last/change 允许无参。
type Param struct {
	Count    int           // #N（0=未指定）
	Duration time.Duration // 时间窗（0=未指定）
	Shift    time.Duration // 位移绝对值（0=无位移）
	Text     string        // 原始参数文本（展开 {$X} 前，原样保存便于诊断）
}

// ParseParam 解析函数参数文本。 {$X} 全局宏应在展开后传入
// （校验场景可先经 evalMacrosStub 把 {$X} 替换为 1）。
func ParseParam(s string) (Param, error) {
	p := Param{Text: s}
	if strings.TrimSpace(s) == "" {
		return p, nil
	}
	body, shift, had := splitShift(s)
	if had {
		d, err := parseShift(shift)
		if err != nil {
			return p, fmt.Errorf("invalid time shift %q (support :now-1d, :now-1h30m)", shift)
		}
		p.Shift = d
	}
	if strings.HasPrefix(body, "#") {
		n, err := strconv.Atoi(body[1:])
		if err != nil || n < 1 {
			return p, fmt.Errorf("invalid sample count %q (expected #N, N >= 1)", body)
		}
		p.Count = n
		return p, nil
	}
	if body == "" {
		return p, fmt.Errorf("empty parameter (only last/change may omit it)")
	}
	d, err := parseDuration(body)
	if err != nil {
		return p, fmt.Errorf("invalid window %q (expected 5m / 300 / #5, optional :now-1d shift)", s)
	}
	p.Duration = d
	return p, nil
}

// splitShift 拆分 "5m:now-1d" → ("5m", "now-1d", true)；无位移 → (s, "", false)。
func splitShift(s string) (body, shift string, had bool) {
	i := strings.LastIndex(s, ":")
	// 位移段以 ":now-" 开头；避免把带逗号的多参数误切（参数列表已由正则限制单参数）。
	if i > 0 && strings.HasPrefix(s[i:], ":now-") {
		return s[:i], s[i+1:], true
	}
	return s, "", false
}

// parseDuration 解析 Zabbix 时间窗：单值秒数（"300"）或 1h/30m/1h30m/1d1w 组合。
func parseDuration(s string) (time.Duration, error) {
	if n, err := strconv.ParseFloat(s, 64); err == nil {
		return time.Duration(float64(time.Second) * n), nil
	}
	total := time.Duration(0)
	matches := durUnitRe.FindAllStringSubmatch(s, -1)
	if len(matches) == 0 {
		return 0, fmt.Errorf("not a duration")
	}
	joined := strings.Builder{}
	for _, m := range matches {
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, err
		}
		total += time.Duration(n * float64(timeUnit(m[2])))
		joined.WriteString(m[1] + m[2])
	}
	if joined.String() != s {
		return 0, fmt.Errorf("mixed unsupported tokens")
	}
	return total, nil
}

// parseShift 解析位移正文 "now-1d"/"now-1h30m"（只支持向过去位移；禁止绝对时段 now/…）。
func parseShift(s string) (time.Duration, error) {
	if !strings.HasPrefix(s, "now-") {
		return 0, fmt.Errorf("unsupported shift")
	}
	body := s[len("now-"):]
	if body == "" {
		return 0, fmt.Errorf("empty shift")
	}
	total := time.Duration(0)
	joined := strings.Builder{}
	for _, m := range durUnitRe.FindAllStringSubmatch(body, -1) {
		n, err := strconv.ParseFloat(m[1], 64)
		if err != nil {
			return 0, err
		}
		total += time.Duration(n * float64(timeUnit(m[2])))
		joined.WriteString(m[1] + m[2])
	}
	if joined.String() != body {
		return 0, fmt.Errorf("unsupported shift format")
	}
	return total, nil
}

func timeUnit(u string) time.Duration {
	switch u {
	case "s":
		return time.Second
	case "m":
		return time.Minute
	case "h":
		return time.Hour
	case "d":
		return 24 * time.Hour
	case "w":
		return 7 * 24 * time.Hour
	}
	return time.Second
}

// ---------------------------------------------------------------------------
// 解析与重写
// ---------------------------------------------------------------------------

// Ref 是表达式中的一个指标引用（历史函数或裸占位）。
// Var 是重写后表达式中的变量名（__zN），引擎按该名注入解析数值。
type Ref struct {
	Var    string `json:"var"`    // __z0、__z1 … 顺序稳定
	Fn     string `json:"fn"`     // last/avg/min/max/sum/delta/count/nodata/change
	Group  string `json:"group"`  // {{GROUP.SYMBOL}} 的 group
	Symbol string `json:"symbol"` // {{GROUP.SYMBOL}} 的 symbol
	Param  Param  `json:"-"`      // 函数参数（解析后）
}

// Groups 返回引用集合中去重后的采集组名（引擎按组抽取实时值）。
func Groups(refs []Ref) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, r := range refs {
		if r.Group != "" && !seen[r.Group] {
			seen[r.Group] = true
			out = append(out, r.Group)
		}
	}
	return out
}

// evalMacrosStub 展开前的校验桩：把 {$X} 全局宏替换为数值 1（参数与阈值均按占位校验）。
func evalMacrosStub(s string) string {
	return globalMacroRe.ReplaceAllString(s, "1")
}

// Analyze 把触发器表达式改写为 expr-lang 可求值形式。
//   - 函数调用 fn({{G.S}}[,param]) → __zN，并记录 Ref（fn/group/symbol/param）
//   - 裸 {{GROUP.SYMBOL}}（不在函数内）→ __zN，按 last 处理（兼容既有模板）
//   - 运算符与数值后缀重写为 expr-lang 语法
//
// 返回 (refs, rewrittenExpr, err)。引用为空 = 表达式不绑定采集指标（校验阶段报错）。
func Analyze(exprStr string) ([]Ref, string, error) {
	refs := []Ref{}
	addRef := func(fn, group, symbol, origParam string) (string, error) {
		p, err := ParseParam(evalMacrosStub(origParam))
		if err != nil {
			return "", fmt.Errorf("function %s: %w", fn, err)
		}
		if fnNeedsParam(fn) && p.Count == 0 && p.Duration == 0 {
			return "", fmt.Errorf("function %s requires a window parameter (e.g. %s({{group.symbol}},5m))", fn, fn)
		}
		v := fmt.Sprintf("__z%d", len(refs))
		refs = append(refs, Ref{Var: v, Fn: fn, Group: group, Symbol: symbol, Param: p})
		return v, nil
	}

	var b strings.Builder
	last := 0
	matches := fnCallRe.FindAllStringSubmatchIndex(exprStr, -1)
	for _, m := range matches {
		fn := exprStr[m[2]:m[3]]
		ph := exprStr[m[4]:m[5]]
		param := ""
		if m[6] >= 0 {
			param = exprStr[m[6]:m[7]]
		}
		g, s, ok := parsePlaceholder(ph)
		if !ok {
			return nil, "", fmt.Errorf("metric reference %q must use {{group.symbol}} form", ph)
		}
		v, err := addRef(fn, g, s, param)
		if err != nil {
			return nil, "", err
		}
		b.WriteString(exprStr[last:m[0]])
		b.WriteString(v)
		last = m[1]
	}
	body := exprStr[last:]
	// 剩余裸占位按 last 处理（兼容：与函数内引用一致的可求值语义）。
	badForm := ""
	body = macroRe.ReplaceAllStringFunc(body, func(ph string) string {
		g, s, ok := parsePlaceholder(ph)
		if !ok {
			badForm = ph
			return ph
		}
		v, _ := addRef(FnLast, g, s, "") // last 无参必成功
		return v
	})
	if badForm != "" {
		return nil, "", fmt.Errorf(`metric reference %q must use {{group.symbol}} form`, badForm)
	}
	b.WriteString(body)

	rewritten := b.String()
	rewritten = rewriteOperators(rewritten)
	rewritten = rewriteSuffixes(rewritten)
	return refs, rewritten, nil
}

// parsePlaceholder 校验 {{GROUP.SYMBOL}} 全形并拆分（兼容裸 {{SYMBOL}}：group=""，仅引擎侧使用）。
// 校验场景（Validate）要求 group 前缀，裸 symbol 在模板触发器中报错。
func parsePlaceholder(ph string) (group, symbol string, ok bool) {
	if m := qualifiedRe.FindStringSubmatch(ph); m != nil {
		return m[1], m[2], true
	}
	name := strings.Trim(ph, "{}")
	if name == "" || strings.ContainsAny(name, "$/@/ ") {
		return "", "", false
	}
	for _, c := range name {
		if !(c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
			return "", "", false
		}
	}
	return "", name, true
}

// rewriteOperators 把 Zabbix 运算符改写为 expr-lang 语法：`<>`→`!=`、单 `=`→`==`。
// 字符串字面量中的内容不处理。
func rewriteOperators(s string) string {
	return rewriteOutsideStrings(s, func(seg string) string {
		seg = strings.ReplaceAll(seg, "<>", "!=")
		// 裸 = → ==（保留已有 ==/!=/<=/>=）
		var out strings.Builder
		for i := 0; i < len(seg); i++ {
			c := seg[i]
			switch {
			case c == '=':
				if i < len(seg)-1 && (seg[i+1] == '=') {
					out.WriteByte('=')
					out.WriteByte('=')
					i++
				} else if i > 0 && (seg[i-1] == '=' || seg[i-1] == '<' || seg[i-1] == '>' || seg[i-1] == '!') {
					out.WriteByte('=')
				} else {
					out.WriteString("==")
				}
			default:
				out.WriteByte(c)
			}
		}
		return out.String()
	})
}

// rewriteSuffixes 把 Zabbix 数值后缀常量改写为乘法表达式：
// 10G → 1073741824（1024 进制），5m → 300（秒）。
// 边界校验：数值前不能贴标识符字符（防拼接名），后缀后不能贴标识符字符（防 G0/0 之类独立 token）。
func rewriteSuffixes(s string) string {
	return rewriteOutsideStrings(s, func(seg string) string {
		seg = rewriteSuffixKind(seg, memSuffixRe, memMultiplier)
		return rewriteSuffixKind(seg, timeSuffixRe, timeUnitNA)
	})
}

func memMultiplier(u string) float64 {
	m := 1024.0
	switch u {
	case "K":
		return m
	case "M":
		return m * m
	case "G":
		return m * m * m
	case "T":
		return m * m * m * m
	case "P":
		return m * m * m * m * m
	case "E":
		return m * m * m * m * m * m
	}
	return 1
}

// timeUnitNA 供常量改写用（timeUnit 的字符串 API 适配）。
func timeUnitNA(u string) float64 { return float64(timeUnit(u)) }

// rewriteSuffixKind 应用单类后缀改写（Go regexp 无环视，边界手工校验）。
func rewriteSuffixKind(s string, re *regexp.Regexp, mult func(string) float64) string {
	matches := re.FindAllStringSubmatchIndex(s, -1)
	if len(matches) == 0 {
		return s
	}
	var out strings.Builder
	last := 0
	for _, m := range matches {
		num, unit := s[m[2]:m[3]], s[m[4]:m[5]]
		if m[2] > 0 && isIdentChar(s[m[2]-1]) {
			continue // 数值与左侧标识符相贴（如 1e6 的 6 前是 e；匹配的数字部分会带边界截断——直接跳过本次）
		}
		if m[5] < len(s) && isIdentChar(s[m[5]]) {
			continue // 后缀后接标识符字符（如 G0/0 中 G 后有 0）
		}
		n, err := strconv.ParseFloat(num, 64)
		if err != nil {
			continue
		}
		out.WriteString(s[last:m[0]])
		out.WriteString(strconv.FormatFloat(n*mult(unit), 'f', -1, 64))
		last = m[5]
	}
	out.WriteString(s[last:])
	return out.String()
}

func isIdentChar(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// rewriteOutsideStrings 对字符串字面量之外的片段应用 fn（引号内容原文保留）。
func rewriteOutsideStrings(s string, fn func(string) string) string {
	var out strings.Builder
	segStart := 0
	inStr := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inStr {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if c == '"' {
				out.WriteString(s[segStart : i+1]) // 字符串字面量原文（含闭引号）
				inStr = false
				segStart = i + 1
			}
			continue
		}
		if c == '"' {
			if segStart < i {
				out.WriteString(fn(s[segStart:i]))
			}
			out.WriteByte(c) // 开引号
			inStr = true
			segStart = i + 1
		}
	}
	if inStr {
		// 引号不闭合：尾部按原文回写（语法错误让编译阶段报出）
		out.WriteString(s[segStart:])
	} else if segStart < len(s) {
		out.WriteString(fn(s[segStart:]))
	}
	return out.String()
}

// ---------------------------------------------------------------------------
// 校验
// ---------------------------------------------------------------------------

// Validate 静态校验触发器表达式（模板保存与内置模板同步前调用）：
//   - 至少一个 {{GROUP.SYMBOL}} 指标引用
//   - 每个引用形式合法、函数参数可解析
//   - {$MACRO} 桩展开 + 函数改写后能被 expr-lang 编译并求值为布尔
//
// 只做语法级校验；真实取值语义属于运行期（_series 缺数当 NaN 处理）。
func Validate(exprStr, where string) error {
	if strings.TrimSpace(exprStr) == "" {
		return fmt.Errorf("%s: expression is required", where)
	}
	refs, rewritten, err := Analyze(evalMacrosStub(exprStr))
	if err != nil {
		return fmt.Errorf("%s: %v", where, err)
	}
	if len(refs) == 0 {
		return fmt.Errorf("%s: expression must reference at least one {{group.symbol}} placeholder", where)
	}
	env := map[string]float64{}
	for _, r := range refs {
		env[r.Var] = 1
		if r.Group == "" {
			return fmt.Errorf("%s: metric reference {{%s}} must use {{group.symbol}} form (group prefix required)", where, r.Symbol)
		}
		if r.Fn != FnLast && r.Fn != FnChange {
			if r.Param.Duration > 48*time.Hour {
				return fmt.Errorf("%s: function %s window %s exceeds 48h limit (raw history lookback)", where, r.Fn, r.Param.Text)
			}
		}
	}
	program, err := expr.Compile(rewritten, expr.AllowUndefinedVariables(), expr.AsBool())
	if err != nil {
		return fmt.Errorf("%s: expression compile failed: %v (rewritten: %s)", where, err, rewritten)
	}
	out, err := expr.Run(program, env)
	if err != nil {
		return fmt.Errorf("%s: expression eval failed: %v", where, err)
	}
	if _, ok := out.(bool); !ok {
		return fmt.Errorf("%s: expression must evaluate to a boolean", where)
	}
	return nil
}

// FreshnessWindowUpperBound 是窗口函数允许的最大回看跨度（与引擎 raw 查询上限一致）。
const FreshnessWindowUpperBound = 48 * time.Hour
