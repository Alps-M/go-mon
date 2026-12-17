package template

import (
	"strings"
	"testing"

	"go-mon/internal/domain"
)

// TestDiscoveryProcessingParse 发现列文本预处理步骤的 YAML 解析：
// processing[0].mac 挂载到 DiscoveryDef，旧模板（无 processing）不受影响。
func TestDiscoveryProcessingParse(t *testing.T) {
	yamlText := `
template: t
metric_groups:
  - name: wlan
    interval: 60s
    discovery:
      - macro: StationMACAddress
        oid: 1.3.6.1.4.1.25506.2.75.3.1.1.1.23
        processing:
          - mac: {}
      - macro: StationSSIDName
        oid: 1.3.6.1.4.1.25506.2.75.3.1.1.1.12
`
	f, err := Parse(yamlText)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	g := f.Groups[0]
	if len(g.Discovery) != 2 {
		t.Fatalf("discovery rows = %d, want 2", len(g.Discovery))
	}
	if len(g.Discovery[0].Processing) != 1 || g.Discovery[0].Processing[0].Mac == nil {
		t.Fatalf("discovery[0] processing = %+v, want one mac step", g.Discovery[0].Processing)
	}
	if len(g.Discovery[1].Processing) != 0 {
		t.Fatalf("discovery[1] processing = %+v, want empty", g.Discovery[1].Processing)
	}
}

// TestTransformsParseAndCompile 模板级预处理定义解析 + 发现列引用校验。
func TestTransformsParseAndCompile(t *testing.T) {
	yamlText := `
template: t
metric_groups:
  - name: wlan
    interval: 60s
    discovery:
      - macro: StationMACAddress
        oid: 1.3.6.1.4.1.25506.2.75.3.1.1.1.23
        transforms:
          - mac
`
	f, err := Parse(yamlText)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := f.Groups[0].Discovery[0].Transforms; len(got) != 1 || got[0] != "mac" {
		t.Fatalf("transforms parse = %v, want [mac]", got)
	}
}

// TestValidateTransformRefs 预处理引用校验：内置引用通过、自定义定义通过、未知引用报错。
func TestValidateTransformRefs(t *testing.T) {
	base := func() *domain.CollectionPlan {
		return &domain.CollectionPlan{Groups: []domain.MetricGroup{{
			Name:      "wlan",
			Discovery: []domain.DiscoveryDef{{Macro: "m", OID: "1.2.3", Transforms: []string{"mac"}}},
		}}}
	}
	if err := validateTransformRefs(base()); err != nil {
		t.Fatalf("builtin ref rejected: %v", err)
	}
	p := base()
	p.Transforms = []domain.TransformDef{{Name: "upper", Kind: "upper"}}
	p.Groups[0].Discovery[0].Transforms = []string{"upper", "mac"}
	if err := validateTransformRefs(p); err != nil {
		t.Fatalf("custom ref rejected: %v", err)
	}
	p.Groups[0].Discovery[0].Transforms = []string{"typo"}
	if err := validateTransformRefs(p); err == nil || !strings.Contains(err.Error(), `unknown transform "typo"`) {
		t.Fatalf("unknown ref accepted, err=%v", err)
	}
}
