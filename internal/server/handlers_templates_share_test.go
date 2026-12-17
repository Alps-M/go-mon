package server

import (
	"encoding/json"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// TestParseTemplateIDs 校验 ids 查询参数解析。
func TestParseTemplateIDs(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    []int64
		wantErr bool
	}{
		{"空参数返回空", "", nil, false},
		{"空白参数返回空", "  ", nil, false},
		{"单个 ID", "7", []int64{7}, false},
		{"逗号分隔含空段", "1, 2,,3", []int64{1, 2, 3}, false},
		{"非法 ID 报错", "1,x,3", nil, true},
		{"非正数报错", "0", nil, true},
		{"负数报错", "-2", nil, true},
	}
	for _, c := range cases {
		got, err := parseTemplateIDs(c.raw)
		if c.wantErr {
			if err == nil {
				t.Errorf("%s: want error, got ids=%v", c.name, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected error %v", c.name, err)
			continue
		}
		if len(got) != len(c.want) {
			t.Errorf("%s: ids = %v, want %v", c.name, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: ids = %v, want %v", c.name, got, c.want)
				break
			}
		}
	}
}

// TestResolveImportAction 校验冲突语义：不存在即建、同名默认跳过、
// overwrite=true 才覆盖更新。
func TestResolveImportAction(t *testing.T) {
	existing := map[string]int64{"a": 1}
	cases := []struct {
		name      string
		item      string
		overwrite bool
		want      string
	}{
		{"不存在即新建（无论 overwrite）", "b", false, "create"},
		{"不存在且 overwrite 也是新建", "b", true, "create"},
		{"同名默认跳过", "a", false, ""},
		{"同名且 overwrite 覆盖更新", "a", true, "update"},
	}
	for _, c := range cases {
		if got := resolveImportAction(c.item, existing, c.overwrite); got != c.want {
			t.Errorf("%s: resolveImportAction(%q) = %q, want %q", c.name, c.item, got, c.want)
		}
	}
}

// TestTemplateImportResultShape 校验结果摘要的 JSON 字段名（前端契约）。
func TestTemplateImportResultShape(t *testing.T) {
	res := templateImportResult{Created: 1, Updated: 2, Skipped: 3, Errors: []string{"x"}}
	b, err := json.Marshal(res)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{`"created":1`, `"updated":2`, `"skipped":3`, `"errors":["x"]`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("json missing %s: %s", want, b)
		}
	}
}

// TestTemplateBundleUnmarshalJSONAndYAML 导入容器解析：导入端统一走 yaml.Unmarshal，
// JSON 是 YAML 子集——YAML 容器与旧版导出的 JSON 包都必须能解析。
func TestTemplateBundleUnmarshalJSONAndYAML(t *testing.T) {
	yamlBody := `kind: go-mon-template-bundle
version: 1
exported_at: 2026-12-17T00:00:00Z
templates:
  - name: demo
    yaml: |
      metrics:
        - oid: 1.3.6.1.2.1.1.3.0
`
	var fromYAML templateBundle
	if err := yaml.Unmarshal([]byte(yamlBody), &fromYAML); err != nil {
		t.Fatalf("yaml unmarshal: %v", err)
	}
	if fromYAML.Kind != "go-mon-template-bundle" || fromYAML.Version != 1 || len(fromYAML.Templates) != 1 || fromYAML.Templates[0].Name != "demo" {
		t.Fatalf("yaml bundle wrong: %+v", fromYAML)
	}
	if !strings.Contains(fromYAML.Templates[0].Yaml, "1.3.6.1.2.1.1.3.0") {
		t.Errorf("yaml literal block lost content: %q", fromYAML.Templates[0].Yaml)
	}

	jsonBody := `{"kind":"go-mon-template-bundle","version":1,"templates":[{"name":"demo","yaml":"metrics: {}"}]}`
	var fromJSON templateBundle
	if err := yaml.Unmarshal([]byte(jsonBody), &fromJSON); err != nil {
		t.Fatalf("json via yaml unmarshal: %v", err)
	}
	if len(fromJSON.Templates) != 1 || fromJSON.Templates[0].Name != "demo" {
		t.Fatalf("json bundle wrong: %+v", fromJSON)
	}
}

// TestTemplateBundleMarshalYAMLShape YAML 导出结构：顶层键与 templates 项键名（前端/人读契约）。
func TestTemplateBundleMarshalYAMLShape(t *testing.T) {
	b := templateBundle{Kind: "go-mon-template-bundle", Version: 1,
		Templates: []templateBundleItem{{Name: "demo", Yaml: "metrics: {}"}}}
	out, err := yaml.Marshal(b)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, want := range []string{"kind: go-mon-template-bundle", "version: 1", "- name: demo", "yaml:"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("yaml export missing %q:\n%s", want, out)
		}
	}
}
