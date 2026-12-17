// Package alerting 的触发器验证（dry-run）：对表达式做一次纯计算，
// 返回每个"设备×实例"的计算过程（各引用取值、代入后表达式、求值结果），
// 不写事件状态、不发通知。供模板触发器页面的"验证"功能使用。
package alerting

import (
	"context"
	"fmt"
	"math"
	"sort"

	"go-mon/internal/storage"
	"go-mon/internal/triggerexpr"
)

// TriggerDebugRef 是计算过程中单个引用的取值明细。
type TriggerDebugRef struct {
	Ref    string  `json:"ref"` // 原始引用文本（如 last({{interfaces.ifhighspeed}})）
	Var    string  `json:"var"` // 代入变量名（__z0）
	Fn     string  `json:"fn"`  // last/avg/min/max/...
	Group  string  `json:"group"`
	Symbol string  `json:"symbol"`
	Value  float64 `json:"value"` // 解析到的数值
	Known  bool    `json:"known"` // 是否有数据（false=无数据按 NaN 参与）
}

// TriggerDebugRow 是一个"设备×实例"桶的计算过程。
type TriggerDebugRow struct {
	DeviceID   int64             `json:"device_id"`
	DeviceName string            `json:"device_name"`
	Instance   string            `json:"instance"`        // 实例段原值（ifindex 等，作为选择键）
	Label      string            `json:"label,omitempty"` // Zabbix 图例式展示名（ifname (ifalias) 等）
	Refs       []TriggerDebugRef `json:"refs"`
	Rewritten  string            `json:"rewritten"` // 引用代入数值后的表达式
	Satisfied  *bool             `json:"satisfied"` // 求值结果；nil=unknown（全部引用无数据/求值失败）
	Error      string            `json:"error,omitempty"`
}

// DebugEvaluateExpr 对触发器表达式做一次 dry-run 求值：
// 返回每个实例的计算过程（引用取值、代入表达式、结果），不改变任何事件状态。
// deviceID>0 时只评估该设备；=0 评估全部引用组的有值实例。
func (e *Engine) DebugEvaluateExpr(ctx context.Context, exprText, recoveryExpr string, deviceID int64) ([]TriggerDebugRow, error) {
	if exprText == "" {
		return nil, fmt.Errorf("表达式为空")
	}
	e.mu.Lock()
	macros := e.macros
	e.mu.Unlock()
	problemStr := expandGlobalMacros(exprText, macros)
	pRefs, pRewritten, err := triggerexpr.Analyze(problemStr)
	if err != nil {
		return nil, fmt.Errorf("表达式解析失败: %w", err)
	}
	var rRefs []triggerexpr.Ref
	if recoveryExpr != "" {
		_, _, err = triggerexpr.Analyze(expandGlobalMacros(recoveryExpr, macros))
		if err != nil {
			return nil, fmt.Errorf("恢复表达式解析失败: %w", err)
		}
	}

	// 抓取引用组的实时值（限设备时只取该设备）
	groups := triggerexpr.Groups(pRefs)
	for _, g := range triggerexpr.Groups(rRefs) {
		if g != "" && !containsString(groups, g) {
			groups = append(groups, g)
		}
	}
	if len(groups) == 0 {
		return nil, fmt.Errorf("表达式未引用任何采集组指标")
	}
	merged := [][]storage.CurrentValue{}
	for _, g := range groups {
		if g == "" {
			continue
		}
		values, err := e.store.GetCurrentValuesForSymbol(ctx, g, "")
		if err != nil {
			return nil, fmt.Errorf("获取采集组 %q 实时值失败: %w", g, err)
		}
		merged = append(merged, values)
	}

	// 设备×实例分桶
	type bucketKey struct {
		dev  int64
		inst string
	}
	buckets := map[bucketKey][]storage.CurrentValue{}
	for _, cvs := range merged {
		for _, cv := range cvs {
			buckets[bucketKey{cv.DeviceID, seriesInstance(cv.SeriesKey)}] =
				append(buckets[bucketKey{cv.DeviceID, seriesInstance(cv.SeriesKey)}], cv)
		}
	}

	devNames := map[int64]string{}
	if dvs, err := e.store.ListDevices(ctx); err == nil {
		for _, d := range dvs {
			devNames[d.ID] = d.Name
		}
	}

	rows := make([]TriggerDebugRow, 0, len(buckets))
	for bk, cvs := range buckets {
		if deviceID > 0 && bk.dev != deviceID {
			continue
		}
		row := TriggerDebugRow{
			DeviceID:   bk.dev,
			DeviceName: devNames[bk.dev],
			Instance:   bk.inst,
			Label:      triggerSeriesLabel(cvs, bk.inst),
			Refs:       []TriggerDebugRef{},
		}
		res := newRoundResolver(e, ctx, bk.dev, bk.inst, cvs)
		// 逐引用取值明细（JSON 安全化：NaN/Inf 无法编码，统一按"无数据"输出）
		for _, ref := range pRefs {
			v, known := res.Resolve(ref)
			if math.IsNaN(v) || math.IsInf(v, 0) {
				known = false
				v = 0
			}
			row.Refs = append(row.Refs, TriggerDebugRef{
				Ref: refDisplay(ref), Var: ref.Var, Fn: ref.Fn,
				Group: ref.Group, Symbol: ref.Symbol, Value: v, Known: known,
			})
		}
		// 求值（不写状态）
		sat, _, known, evalErr := resolveAndEval(pRefs, pRewritten, res)
		row.Rewritten = rewriteDisplay(pRefs, pRewritten, row.Refs)
		if evalErr != nil {
			row.Error = evalErr.Error()
		} else if known {
			row.Satisfied = &sat
		}
		rows = append(rows, row)
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].DeviceID != rows[j].DeviceID {
			return rows[i].DeviceID < rows[j].DeviceID
		}
		return rows[i].Instance < rows[j].Instance
	})
	return rows, nil
}

// refDisplay 还原引用的原始文本形态（如 last({{g.s}},#3) 或裸 {{g.s}}）。
func refDisplay(ref triggerexpr.Ref) string {
	name := "{{" + ref.Group + "." + ref.Symbol + "}}"
	if ref.Fn == "last" && ref.Param.Text == "" {
		return "last(" + name + ")"
	}
	if ref.Param.Text == "" {
		return ref.Fn + "(" + name + ")"
	}
	return ref.Fn + "(" + name + "," + ref.Param.Text + ")"
}

// rewriteDisplay 把代入后表达式中的 __zN 变量还原为"引用=值"形态，便于阅读。
func rewriteDisplay(refs []triggerexpr.Ref, rewritten string, details []TriggerDebugRef) string {
	out := rewritten
	for i, ref := range refs {
		if i >= len(details) {
			break
		}
		val := "NaN(无数据)"
		if details[i].Known {
			val = CompactUnit(details[i].Value, "")
		}
		out = replaceAllVar(out, ref.Var, refDisplay(ref)+"="+val)
	}
	return out
}

func replaceAllVar(s, variable, replacement string) string {
	out := ""
	for {
		idx := indexOf(s, variable)
		if idx < 0 {
			return out + s
		}
		// 变量边界检查：后一字符不能是字母/数字/下划线（__z1 与 __z10 区分）
		end := idx + len(variable)
		if end < len(s) && isWordByte(s[end]) {
			out += s[:end]
			s = s[end:]
			continue
		}
		out += s[:idx] + replacement
		s = s[end:]
	}
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9')
}

// TriggerInputRef 是表达式解析出的单个指标引用（展示形态 + 定位信息）。
type TriggerInputRef struct {
	Ref    string `json:"ref"` // last({{g.s}}) 展示形态
	Fn     string `json:"fn"`  // last/avg/min/max/...
	Group  string `json:"group"`
	Symbol string `json:"symbol"`
}

// TriggerInputVal 是单个实例上一个引用的最新原始值（未套窗口函数）。
type TriggerInputVal struct {
	Ref    string  `json:"ref"`
	Group  string  `json:"group"`
	Symbol string  `json:"symbol"`
	Value  float64 `json:"value"`
	Known  bool    `json:"known"`
}

// TriggerInputRow 是一个"设备×实例"桶的最新原始值快照（验证流程的「获取值」步数据）。
type TriggerInputRow struct {
	DeviceID   int64             `json:"device_id"`
	DeviceName string            `json:"device_name"`
	Instance   string            `json:"instance"`
	Label      string            `json:"label,omitempty"` // 接口图例名（ifname (ifalias)），前端优先展示
	Values     []TriggerInputVal `json:"values"`
}

// triggerSeriesLabel 实例的 Zabbix 图例式展示名：取桶内首个带接口名的系列，
// 显示 ifname（ifalias 相异时以 "名称 (别名)" 组合），无接口名回退 ifdescr，
// 再无则用实例段原值（组级/未标注系列）。与 handlers_cards.instanceLabel、
// engine.buildPayload 的实例取值惯例保持一致。
func triggerSeriesLabel(cvs []storage.CurrentValue, fallback string) string {
	for _, cv := range cvs {
		name := cv.Labels["ifname"]
		if name == "" {
			name = cv.Labels["ifdescr"]
		}
		if name == "" {
			continue
		}
		if alias := cv.Labels["ifalias"]; alias != "" && alias != name {
			return name + " (" + alias + ")"
		}
		return name
	}
	return fallback
}

// TriggerInputs 解析表达式的指标引用，并给出各实例的最新原始值快照
// （验证弹窗「选择设备 → 选择接口 → 获取值」流程的数据源；deviceID=0 时全部设备）。
// 与 DebugEvaluateExpr 的差别：只取值不求值，供界面先选实例再触发计算。
func (e *Engine) TriggerInputs(ctx context.Context, exprText string, deviceID int64) ([]TriggerInputRef, []TriggerInputRow, error) {
	if exprText == "" {
		return nil, nil, fmt.Errorf("表达式为空")
	}
	e.mu.Lock()
	macros := e.macros
	e.mu.Unlock()
	problemStr := expandGlobalMacros(exprText, macros)
	pRefs, _, err := triggerexpr.Analyze(problemStr)
	if err != nil {
		return nil, nil, fmt.Errorf("表达式解析失败: %w", err)
	}
	groups := triggerexpr.Groups(pRefs)
	if len(groups) == 0 {
		return nil, nil, fmt.Errorf("表达式未引用任何采集组指标")
	}

	refs := make([]TriggerInputRef, 0, len(pRefs))
	for _, ref := range pRefs {
		refs = append(refs, TriggerInputRef{Ref: refDisplay(ref), Fn: ref.Fn, Group: ref.Group, Symbol: ref.Symbol})
	}

	merged := [][]storage.CurrentValue{}
	for _, g := range groups {
		if g == "" {
			continue
		}
		values, err := e.store.GetCurrentValuesForSymbol(ctx, g, "")
		if err != nil {
			return nil, nil, fmt.Errorf("获取采集组 %q 实时值失败: %w", g, err)
		}
		merged = append(merged, values)
	}

	type bucketKey struct {
		dev  int64
		inst string
	}
	buckets := map[bucketKey][]storage.CurrentValue{}
	var order []bucketKey
	have := map[bucketKey]bool{}
	for _, cvs := range merged {
		for _, cv := range cvs {
			if deviceID > 0 && cv.DeviceID != deviceID {
				continue
			}
			k := bucketKey{cv.DeviceID, seriesInstance(cv.SeriesKey)}
			if !have[k] {
				have[k] = true
				order = append(order, k)
			}
			buckets[k] = append(buckets[k], cv)
		}
	}

	devNames := map[int64]string{}
	if dvs, err := e.store.ListDevices(ctx); err == nil {
		for _, d := range dvs {
			devNames[d.ID] = d.Name
		}
	}

	rows := make([]TriggerInputRow, 0, len(order))
	for _, k := range order {
		cvs := buckets[k]
		row := TriggerInputRow{DeviceID: k.dev, DeviceName: devNames[k.dev], Instance: k.inst, Label: triggerSeriesLabel(cvs, k.inst), Values: []TriggerInputVal{}}
		for _, ref := range pRefs {
			var raw float64
			known := false
			for _, cv := range cvs {
				grp, sym := seriesGroupSymbol(cv.SeriesKey)
				if grp == ref.Group && sym == ref.Symbol && cv.Value != nil {
					raw = *cv.Value
					known = true
					break
				}
			}
			if math.IsNaN(raw) || math.IsInf(raw, 0) {
				known = false
				raw = 0
			}
			row.Values = append(row.Values, TriggerInputVal{Ref: refDisplay(ref), Group: ref.Group, Symbol: ref.Symbol, Value: raw, Known: known})
		}
		rows = append(rows, row)
	}
	return refs, rows, nil
}
