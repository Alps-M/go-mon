// 模板触发器（triggers 段）的解析与校验。
// 语义对齐 Zabbix trigger：触发器定义在模板上，引用采集组/指标宏 {{group.symbol}}
// 与全局宏 {$NAME}；表达式支持 Zabbix 历史函数（last/avg/min/max/…，
// 静态解析见 triggerexpr 包），可配置 OK 事件生成模式（recovery_mode）、
// 恢复表达式（滞后区）与持续时间（for_duration）。
package template

import (
	"fmt"
	"strings"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/triggerexpr"
)

// FirstExprRef 提取触发器表达式中首个 {{GROUP.SYMBOL}} 引用，
// 返回 (group, symbol, ok)。告警引擎以此圈定规则的评估范围
// （组名限定设备侧 series，symbol 决定主指标）。
func FirstExprRef(exprStr string) (group, symbol string, ok bool) {
	m := triggerReplacer(exprStr)
	if m == "" {
		return "", "", false
	}
	return firstRef(m)
}

// triggerReplacer 提取首个 {{GROUP.SYMBOL}} 占位文本（裸占位或函数内占位均可）。
func triggerReplacer(exprStr string) string {
	// 简化实现：直接找 {{...}} 片段（函数调用分析不改变占位本身的文本）。
	i := strings.Index(exprStr, "{{")
	if i < 0 {
		return ""
	}
	j := strings.Index(exprStr[i:], "}}")
	if j < 0 {
		return ""
	}
	return exprStr[i : i+j+2]
}

// firstRef 拆分 {{GROUP.SYMBOL}} → (group, symbol)（兼容裸 {{SYMBOL}}：group=""）。
func firstRef(ph string) (group, symbol string, ok bool) {
	body := strings.Trim(ph, "{}")
	body = strings.Trim(body, " ")
	name, _, found := strings.Cut(body, ".")
	if !found {
		return "", body, name != ""
	}
	return name, body[len(name)+1:], name != ""
}

// validateTriggerExpressionSyntax 校验触发器表达式语法（走 triggerexpr 包）：
//   - 至少引用一个 {{group.symbol}} 指标（支持历史函数包裹或裸占位）
//   - 历史函数参数合法（时间窗 / #N / 时间位移；窗口 ≤ 48h）
//   - {$MACRO} 桩展开 + 运算符/后缀重写后，表达式能编译为布尔结果
//
// 只做静态语法校验，不评估真实值（真实值依设备而定）。
func validateTriggerExpressionSyntax(exprStr, where string) error {
	return triggerexpr.Validate(exprStr, where)
}

// TriggerRules 将模板 YAML 的 triggers 段转换为待同步的告警规则列表
// （存储层 SyncTemplateTriggers 的输入）。服务端保存模板与内置模板
// 启动同步共用，保证两处行为一致。
func TriggerRules(yamlText string) ([]domain.TemplateTriggerRule, error) {
	f, err := Parse(yamlText)
	if err != nil {
		return nil, err
	}
	// 第一遍：收集触发器 name/key 索引（依赖引用按 name 或 key 均可，归一化为 Key）。
	keyByName := map[string]string{}   // name → key
	keySet := map[string]bool{}        // key → 存在
	for i := range f.Triggers {
		t := &f.Triggers[i]
		key := t.TriggerKey()
		if key == "" {
			continue
		}
		keySet[key] = true
		if name := strings.TrimSpace(t.Name); name != "" {
			keyByName[name] = key
		}
	}
	resolveDep := func(ref, where string) (string, error) {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			return "", fmt.Errorf("%s: depends_on entry is empty", where)
		}
		if keySet[ref] {
			return ref, nil // 直接引用 key
		}
		if key, ok := keyByName[ref]; ok {
			return key, nil // 引用 name → 归一化为 key
		}
		return "", fmt.Errorf("%s: depends_on %q not found in this template's triggers", where, ref)
	}
	rules := make([]domain.TemplateTriggerRule, 0, len(f.Triggers))
	for i := range f.Triggers {
		t := &f.Triggers[i]
		key := t.TriggerKey()
		if key == "" {
			continue
		}
		group, symbol, _ := FirstExprRef(t.Expr)
		sev := t.Severity
		if !domain.IsValidSeverity(sev) {
			sev = domain.AlertSeverityWarning
		}
		enabled := true
		if t.Enabled != nil {
			enabled = *t.Enabled
		}
		mode, err := domain.NormalizeRecoveryMode(t.RecoveryMode, t.RecoveryExpr)
		if err != nil {
			return nil, fmt.Errorf("trigger %q: %v", key, err)
		}
		gw := strings.TrimSpace(t.GraphWindow)
		if _, err := validateGraphWindow(gw); err != nil {
			return nil, fmt.Errorf("trigger %q: %v", key, err)
		}
		var deps []string
		for _, ref := range t.DependsOn {
			d, err := resolveDep(ref, fmt.Sprintf("trigger %q", key))
			if err != nil {
				return nil, err
			}
			if d == key {
				return nil, fmt.Errorf("trigger %q: depends_on itself", key)
			}
			deps = append(deps, d)
		}
		rules = append(rules, domain.TemplateTriggerRule{
			Key: key, Name: t.Name, Expr: t.Expr,
			RecoveryMode: mode, RecoveryExpr: t.RecoveryExpr, ManualClose: t.ManualClose,
			ForDuration: t.ForDuration, Severity: sev, Enabled: enabled,
			DerivedGroup: group, DerivedSymbol: symbol, GraphWindow: gw, DependsOn: deps,
		})
	}
	return rules, nil
}

// ValidateTriggers 校验模板 triggers 段（模板保存与触发器编辑页共用）。
func ValidateTriggers(triggers []domain.TemplateTrigger) error {
	seenKeys := map[string]bool{}
	for i, t := range triggers {
		where := fmt.Sprintf("trigger %d", i+1)
		name := strings.TrimSpace(t.Name)
		if name == "" && t.Key == "" {
			return fmt.Errorf("%s: name (or key) is required", where)
		}
		if name == "" {
			name = t.Key
		}
		if t.Key != "" {
			if seenKeys[t.Key] {
				return fmt.Errorf("%s: duplicate trigger key %q", where, t.Key)
			}
			seenKeys[t.Key] = true
		}
		if strings.TrimSpace(t.Expr) == "" {
			return fmt.Errorf("%s %q: expr is required", where, name)
		}
		if err := validateTriggerExpressionSyntax(t.Expr, fmt.Sprintf("%s %q", where, name)); err != nil {
			return err
		}
		mode, err := domain.NormalizeRecoveryMode(t.RecoveryMode, t.RecoveryExpr)
		if err != nil {
			return fmt.Errorf("%s %q: %v", where, name, err)
		}
		// 恢复表达式只在 recovery_expression 模式下有意义（对齐 Zabbix 字段联动）。
		if mode == domain.RecoveryModeRecoveryExpression {
			if strings.TrimSpace(t.RecoveryExpr) == "" {
				return fmt.Errorf("%s %q: recovery_expr is required when recovery_mode is %s", where, name, mode)
			}
			if err := validateTriggerExpressionSyntax(t.RecoveryExpr, fmt.Sprintf("%s %q recovery", where, name)); err != nil {
				return err
			}
		} else if strings.TrimSpace(t.RecoveryExpr) != "" {
			return fmt.Errorf("%s %q: recovery_expr is only valid when recovery_mode is %s", where, name, domain.RecoveryModeRecoveryExpression)
		}
		if _, err := validateGraphWindow(strings.TrimSpace(t.GraphWindow)); err != nil {
			return fmt.Errorf("%s %q: %v", where, name, err)
		}
		if t.Severity != "" && !domain.IsValidSeverity(t.Severity) {
			return fmt.Errorf("%s %q: severity must be info|warning|average|high|critical", where, name)
		}
		if t.ForDuration < 0 {
			return fmt.Errorf("%s %q: for_duration must be >= 0", where, name)
		}
	}
	// 依赖引用校验（第二遍：需全部触发器索引就绪）：引用须为本模板内触发器
	// （name 或 key），不允许自依赖与重复项；环检测不做（Zabbix 同样允许，
	// 依赖环只会导致互相抑制无死锁风险——纯只读判定，无资源等待）。
	nameToKey := map[string]string{}
	keySet := map[string]bool{}
	for _, t := range triggers {
		key := t.TriggerKey()
		if key == "" {
			continue
		}
		keySet[key] = true
		if name := strings.TrimSpace(t.Name); name != "" {
			nameToKey[name] = key
		}
	}
	for _, t := range triggers {
		key := t.TriggerKey()
		if key == "" || len(t.DependsOn) == 0 {
			continue
		}
		name := strings.TrimSpace(t.Name)
		if name == "" {
			name = key
		}
		seen := map[string]bool{}
		for _, ref := range t.DependsOn {
			ref = strings.TrimSpace(ref)
			if _, ok := keySet[ref]; !ok {
				k, byName := nameToKey[ref]
				if !byName {
					return fmt.Errorf("trigger %q: depends_on %q not found in this template's triggers", name, ref)
				}
				ref = k
			}
			if ref == key {
				return fmt.Errorf("trigger %q: depends_on itself", name)
			}
			if seen[ref] {
				return fmt.Errorf("trigger %q: duplicate depends_on %q", name, ref)
			}
			seen[ref] = true
		}
	}
	return nil
}

// validateGraphWindow 校验触发器级图形时间窗（"5m"/"1h"…）：空=跟随动作/默认；
// 非空必须是合法且在 (0, 48h] 内的时长（与 graph_png.parseGraphWindow 的接受范围一致）。
func validateGraphWindow(s string) (time.Duration, error) {
	if s == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil || d <= 0 || d > 48*time.Hour {
		return 0, fmt.Errorf("graph_window %q must be a duration in (0, 48h], e.g. 5m/15m/1h", s)
	}
	return d, nil
}
