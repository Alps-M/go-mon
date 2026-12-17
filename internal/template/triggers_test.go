// triggers_test.go：模板触发器（triggers 段）校验与同步规则转换的单测。
package template

import (
	"strings"
	"testing"

	"go-mon/internal/domain"
)

const triggersYAML = `
template: demo-if
name: 演示
metric_groups:
  - name: interfaces
    interval: 60s
    metrics:
      - { symbol: ifInUtilPct, oid: ".1.3.6.1.2.1.31.1.1.1.6", type: counter }
triggers:
  - name: 接口利用率过高
    expr: "{{interfaces.ifInUtilPct}} > {$IF_UTIL_WARN}"
    recovery_expr: "{{interfaces.ifInUtilPct}} < {$IF_UTIL_WARN} - 5"
    severity: average
    for_duration: 300
  - key: util-crit
    name: 接口利用率严重过高
    expr: "{{interfaces.ifInUtilPct}} > {$IF_UTIL_CRIT}"
    severity: high
    enabled: false
`

func TestValidateTriggersValid(t *testing.T) {
	f, err := Validate(triggersYAML)
	if err != nil {
		t.Fatalf("Validate triggers yaml: %v", err)
	}
	if len(f.Triggers) != 2 {
		t.Fatalf("triggers = %d, want 2", len(f.Triggers))
	}
	rules, err := TriggerRules(triggersYAML)
	if err != nil {
		t.Fatalf("TriggerRules: %v", err)
	}
	if len(rules) != 2 {
		t.Fatalf("sync rules = %d, want 2", len(rules))
	}
	r := rules[0]
	if r.Key != "接口利用率过高" || r.DerivedGroup != "interfaces" || r.DerivedSymbol != "ifInUtilPct" {
		t.Fatalf("rule0 = %+v", r)
	}
	if r.Severity != domain.AlertSeverityAverage || r.ForDuration != 300 || !r.Enabled {
		t.Fatalf("rule0 fields = %+v", r)
	}
	if rules[1].Key != "util-crit" || rules[1].Enabled {
		t.Fatalf("rule1 = %+v", rules[1])
	}
}

func TestValidateTriggersInvalid(t *testing.T) {
	// 表达式无 {{group.symbol}} 引用
	_, err := Validate(strings.Replace(triggersYAML, `expr: "{{interfaces.ifInUtilPct}} > {$IF_UTIL_WARN}"`, `expr: "1 > 2"`, 1))
	if err == nil {
		t.Fatal("无指标占位的表达式应报错")
	}
	// 不可编译的表达式
	_, err = Validate(strings.Replace(triggersYAML, `expr: "{{interfaces.ifInUtilPct}} > {$IF_UTIL_WARN}"`, `expr: "{{interfaces.ifInUtilPct}} >"`, 1))
	if err == nil {
		t.Fatal("不可编译表达式应报错")
	}
	// 缺 name 与 key
	_, err = Validate(strings.Replace(triggersYAML, "name: 接口利用率过高", `name: ""`, 1))
	if err == nil {
		t.Fatal("缺触发器名应报错")
	}
	// 非法严重级别
	_, err = Validate(strings.Replace(triggersYAML, "severity: average", "severity: alarm", 1))
	if err == nil {
		t.Fatal("非法严重级别应报错")
	}
}

func TestValidateTriggersCompilationPreserved(t *testing.T) {
	// 模板宏在触发器表达式应原样保留（编译期不展开，评估期动态展开）
	f, err := Parse(triggersYAML)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if !strings.Contains(f.Triggers[0].Expr, "{$IF_UTIL_WARN}") {
		t.Fatalf("macro should be preserved in expr, got %q", f.Triggers[0].Expr)
	}
}

// dependsOnYAML 依赖引用（depends_on）样例：按 name 引用 + 按 key 引用混合。
const dependsOnYAML = triggersYAML + `    depends_on: ["接口利用率过高"]
`

func TestTriggerRulesDependsOn(t *testing.T) {
	rules, err := TriggerRules(dependsOnYAML)
	if err != nil {
		t.Fatalf("TriggerRules depends_on: %v", err)
	}
	// util-crit 依赖「接口利用率过高」→ 按 name 引用归一化为该触发器的 Key。
	if len(rules[1].DependsOn) != 1 || rules[1].DependsOn[0] != rules[0].Key {
		t.Fatalf("deps = %v, want [%s]", rules[1].DependsOn, rules[0].Key)
	}
}

func TestValidateTriggersDependsOnInvalid(t *testing.T) {
	// 引用不存在的触发器
	bad := strings.Replace(dependsOnYAML, `"接口利用率过高"`, `"不存在的触发器"`, 1)
	if _, err := Validate(bad); err == nil {
		t.Fatal("引用不存在的触发器应报错")
	}
	// 自依赖
	self := strings.Replace(dependsOnYAML, `    depends_on: ["接口利用率过高"]
`, `    depends_on: ["util-crit"]
`, 1)
	if _, err := Validate(self); err == nil {
		t.Fatal("自依赖应报错")
	}
	// 重复引用
	dup := strings.Replace(dependsOnYAML, `["接口利用率过高"]`, `["接口利用率过高", "接口利用率过高"]`, 1)
	if _, err := Validate(dup); err == nil {
		t.Fatal("重复依赖应报错")
	}
}
