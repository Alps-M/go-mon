package template

import (
	"testing"

	"go-mon/internal/domain"
)

const parentYAML = `
template: parent-base
metric_groups:
  - name: system
    interval: 300s
    metrics:
      - { symbol: sysName, oid: .1.3.6.1.2.1.1.5, type: string }
      - { symbol: sysUptime, oid: .1.3.6.1.2.1.1.3, type: timeticks }
  - name: custom
    interval: 60s
    metrics:
      - { symbol: parentMetric, oid: .1.3.6.1.99.1, type: gauge }
`

const childYAML = `
template: child-switch
extends: parent-base
metric_groups:
  - name: custom
    interval: 30s
    metrics:
      - { symbol: childMetric, oid: .1.3.6.1.99.2, type: counter }
cards:
  - name: 状态
    type: stat
    series:
      - { group: system, symbol: sysName, agg: first, label: 名称 }
`

func TestInheritanceMergesParentGroups(t *testing.T) {
	parent := domain.Template{Name: "parent-base", Yaml: parentYAML}
	child := domain.Template{Name: "child-switch", Yaml: childYAML}
	device := domain.Device{Name: "sw", Auth: domain.SNMPAuth{Version: domain.SNMPVersion2c}}

	plan, err := Compile(device, []domain.Template{child}, []domain.Template{child, parent}, "public", domain.GlobalVars{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 2 {
		t.Fatalf("groups = %d; want 2 (parent system + child custom)", len(plan.Groups))
	}
	var custom *domain.MetricGroup
	for i := range plan.Groups {
		if plan.Groups[i].Name == "custom" {
			custom = &plan.Groups[i]
		}
	}
	if custom == nil || custom.Metrics[0].Symbol != "childMetric" {
		t.Fatal("child must override parent group with same name")
	}
	if custom.Interval != "30s" {
		t.Fatalf("child interval = %q; want 30s", custom.Interval)
	}
	if len(plan.Cards) != 1 || plan.Cards[0].Name != "状态" {
		t.Fatal("child cards must be merged into plan")
	}
}

func TestInheritanceMissingParentFails(t *testing.T) {
	child := domain.Template{Name: "orphan", Yaml: childYAML}
	parent := domain.Template{Name: "parent-base", Yaml: parentYAML}
	device := domain.Device{Name: "sw"}
	// 父模板在全量列表中存在但未挂载 → 合法（继承的核心场景）。
	plan, err := Compile(device, []domain.Template{child}, []domain.Template{child, parent}, "public", domain.GlobalVars{})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Groups) != 2 {
		t.Fatalf("groups = %d; want 2", len(plan.Groups))
	}
	// 父模板不在全量列表 → 报错。
	if _, err := Compile(device, []domain.Template{child}, []domain.Template{child}, "public", domain.GlobalVars{}); err == nil {
		t.Fatal("missing parent in catalog must fail")
	}
}

func TestInheritanceCycleDetected(t *testing.T) {
	a := domain.Template{Name: "a", Yaml: "template: a\nextends: b\n"}
	b := domain.Template{Name: "b", Yaml: "template: b\nextends: a\n"}
	device := domain.Device{Name: "sw"}
	if _, err := Compile(device, []domain.Template{a, b}, []domain.Template{a, b}, "public", domain.GlobalVars{}); err == nil {
		t.Fatal("circular extends must fail")
	}
}
