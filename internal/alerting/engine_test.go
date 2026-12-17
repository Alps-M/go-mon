package alerting

// engine_test.go：告警引擎纯逻辑单测（阈值条件、状态机、动作匹配）。
// 不依赖 DB；引擎与 DB 的集成路径由 storage 层集成测试覆盖。

import (
	"testing"

	"go-mon/internal/domain"
)

func TestCheckCondition(t *testing.T) {
	cases := []struct {
		name      string
		op        string
		threshold float64
		value     float64
		want      bool
	}{
		{"gte 等于阈值", domain.AlertOpGTE, 80, 80, true},
		{"gte 低于阈值", domain.AlertOpGTE, 80, 79.9, false},
		{"gt 等于阈值不算", domain.AlertOpGT, 80, 80, false},
		{"gt 超过阈值", domain.AlertOpGT, 80, 80.1, true},
		{"lte 等于阈值", domain.AlertOpLTE, 10, 10, true},
		{"lte 高于阈值", domain.AlertOpLTE, 10, 10.1, false},
		{"lt 等于阈值不算", domain.AlertOpLT, 10, 10, false},
		{"lt 低于阈值", domain.AlertOpLT, 10, 9.9, true},
		{"eq 命中", domain.AlertOpEQ, 42, 42, true},
		{"eq 浮点不命中", domain.AlertOpEQ, 42, 42.001, false},
		{"neq 命中", domain.AlertOpNEQ, 42, 41, true},
		{"neq 相等不命中", domain.AlertOpNEQ, 42, 42, false},
		{"未知操作符恒不满足", "bogus", 1, 1, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := checkCondition(c.op, c.threshold, c.value); got != c.want {
				t.Fatalf("checkCondition(%s, %v, %v) = %v, want %v", c.op, c.threshold, c.value, got, c.want)
			}
		})
	}
}

func TestClassifyState(t *testing.T) {
	cases := []struct {
		name      string
		satisfied bool
		consec    int
		forCycles int
		want      string
	}{
		{"不满足即恢复", false, 5, 3, domain.AlertStateResolved},
		{"不满足且从未满足也是恢复", false, 0, 1, domain.AlertStateResolved},
		{"首轮满足 for=1 直接 firing", true, 1, 1, domain.AlertStateFiring},
		{"连续不足 for 为 pending", true, 2, 3, domain.AlertStatePending},
		{"连续达到 for 转 firing", true, 3, 3, domain.AlertStateFiring},
		{"连续超过 for 保持 firing", true, 9, 3, domain.AlertStateFiring},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := classifyState(c.satisfied, c.consec, c.forCycles); got != c.want {
				t.Fatalf("classifyState(%v,%v,%v) = %q, want %q", c.satisfied, c.consec, c.forCycles, got, c.want)
			}
		})
	}
}

func TestConditionsMatch(t *testing.T) {
	values := map[string]string{
		domain.CondTypeSeverity:    domain.AlertSeverityHigh,
		domain.CondTypeGroupName:   "interfaces",
		domain.CondTypeDeviceGroup: "总部",
		domain.CondTypeRuleName:    "磁盘使用率过高",
	}

	cases := []struct {
		name   string
		action domain.AlertAction
		want   bool
	}{
		{"无条件全命中", domain.AlertAction{}, true},
		{"级别相等命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "severity", Op: "eq", Value: "high"}}}, true},
		{"级别不等于不命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "severity", Op: "eq", Value: "critical"}}}, false},
		{"级别 ge 大于等于命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "severity", Op: "ge", Value: "warning"}}}, true},
		{"级别 ge 低于实际不命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "severity", Op: "ge", Value: "critical"}}}, false},
		{"采集组命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "group_name", Op: "eq", Value: "interfaces"}}}, true},
		{"采集组不匹配", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "group_name", Op: "eq", Value: "system"}}}, false},
		{"设备组命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "device_group", Op: "eq", Value: "总部"}}}, true},
		{"名称包含命中", domain.AlertAction{Conditions: []domain.ActionCondition{{Type: "rule_name", Op: "like", Value: "磁盘"}}}, true},
		{"all 一票否决", domain.AlertAction{Conditions: []domain.ActionCondition{
			{Type: "severity", Op: "eq", Value: "high"}, {Type: "group_name", Op: "eq", Value: "system"}}}, false},
		{"any 任一满足即命中", domain.AlertAction{CalcType: "any", Conditions: []domain.ActionCondition{
			{Type: "severity", Op: "eq", Value: "high"}, {Type: "group_name", Op: "eq", Value: "system"}}}, true},
		{"旧版 Match 合成条件仍生效", domain.AlertAction{Match: domain.ActionMatch{Severity: "high", GroupName: "interfaces"}}, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a := c.action
			a.Enabled = true
			if got := conditionsMatch(a, values); got != c.want {
				t.Fatalf("conditionsMatch = %v, want %v", got, c.want)
			}
		})
	}
}

func TestEffectiveOperations(t *testing.T) {
	// 旧字段合成单步操作
	a := domain.AlertAction{ChannelIDs: []int64{1, 2}, SendInterval: "30m", EscalateAfter: "1h", EscalateChannelIDs: []int64{3}}
	ops := a.EffectiveOperations()
	if len(ops) != 2 {
		t.Fatalf("legacy ops = %d, want 2", len(ops))
	}
	if ops[0].ChannelIDs[0] != 1 || ops[0].Interval != "30m" {
		t.Fatalf("legacy op0 = %+v", ops[0])
	}
	if ops[1].Delay != "1h" || ops[1].ChannelIDs[0] != 3 {
		t.Fatalf("legacy op1 = %+v", ops[1])
	}
	// operations 已配置优先
	a.Operations = []domain.ActionOperation{{Delay: "5m", ChannelIDs: []int64{9}}}
	if ops := a.EffectiveOperations(); len(ops) != 1 || ops[0].Delay != "5m" {
		t.Fatalf("operations should win, got %+v", ops)
	}
}

func TestFormatValue(t *testing.T) {
	v := 95.5
	if got := FormatValue(&v); got != "95.5" {
		t.Fatalf("FormatValue(95.5) = %q", got)
	}
	if got := FormatValue(nil); got != "-" {
		t.Fatalf("FormatValue(nil) = %q", got)
	}
}

func TestGraphURLFor(t *testing.T) {
	if got := GraphURLFor("", 3); got != "" {
		t.Fatalf("空 baseURL 应返回空，got %q", got)
	}
	if got := GraphURLFor("https://mon.example.com", 3); got != "https://mon.example.com/devices/3" {
		t.Fatalf("GraphURLFor = %q", got)
	}
	if got := GraphURLFor("https://mon.example.com/", 3); got != "https://mon.example.com/devices/3" {
		t.Fatalf("尾斜杠应去除，got %q", got)
	}
}
