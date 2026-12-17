package template

import (
	"testing"

	"go-mon/internal/template/builtin"
)

// MetricMeta 应从内置 if-table 模板提取：单位、卡片指标名、分组实例标签模板。
func TestMetricMetaFromIfTable(t *testing.T) {
	data, err := builtin.FS.ReadFile("if-table.yaml")
	if err != nil {
		t.Fatalf("read builtin if-table.yaml: %v", err)
	}
	meta := ExtractMetricMeta(string(data))

	if got := meta.Units["interfaces/ifHCInOctets"]; got != "bps" {
		t.Errorf("Units[interfaces/ifHCInOctets] = %q, want bps", got)
	}
	if got := meta.Units["interfaces/ifInUtilPct"]; got != "%" {
		t.Errorf("Units[interfaces/ifInUtilPct] = %q, want %%", got)
	}
	if got := meta.Names["interfaces/ifHCInOctets"]; got != "入流量" {
		t.Errorf("Names[interfaces/ifHCInOctets] = %q, want 入流量", got)
	}
	if got := meta.Names["interfaces/ifHCOutOctets"]; got != "出流量" {
		t.Errorf("Names[interfaces/ifHCOutOctets] = %q, want 出流量", got)
	}
	if got := meta.GroupLabels["interfaces"]; got != "{ifname} ({ifalias})" {
		t.Errorf("GroupLabels[interfaces] = %q, want {ifname} ({ifalias})", got)
	}
}

// 无单位/无 label 的系列不写入；非法 YAML 返回空 map。
func TestMetricMetaEdgeCases(t *testing.T) {
	yaml := `
template: mini
name: mini
metric_groups:
  - name: g1
    interval: 60s
    metrics:
      - { symbol: m1, oid: ".1.2.3" }
cards:
  - name: c1
    type: chart
    series:
      - { group: g1, symbol: m1 }
`
	meta := ExtractMetricMeta(yaml)
	if _, ok := meta.Units["g1/m1"]; ok {
		t.Errorf("Units should not contain g1/m1 (no unit configured)")
	}
	if _, ok := meta.Names["g1/m1"]; ok {
		t.Errorf("Names should not contain g1/m1 (no label configured)")
	}
	if len(meta.GroupLabels) != 0 {
		t.Errorf("GroupLabels should be empty (no instance_label)")
	}

	bad := ExtractMetricMeta("::: not yaml {{{")
	if bad.Units == nil || bad.Names == nil || bad.GroupLabels == nil {
		t.Fatalf("invalid yaml should still return initialized empty maps")
	}
	if len(bad.Units) != 0 || len(bad.Names) != 0 || len(bad.GroupLabels) != 0 {
		t.Fatalf("invalid yaml should return empty maps")
	}
}
