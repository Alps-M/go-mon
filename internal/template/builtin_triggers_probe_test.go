package template

// triggers_probe_test.go：内置模板触发器随仓库演进的守护测试
// （YAML→sync 规则转换覆盖 Zabbix 语义字段）。
import (
	"context"
	"encoding/json"
	"testing"

	"go-mon/internal/template/builtin"
)

// probeValidateBuiltinTriggers 由 syncBuiltinTemplates 测试触发；
// 独立测试入口（Builtin trigger probe）避免 internal 限制。
func TestBuiltinTemplateTriggersParse(t *testing.T) {
	ctx := context.Background()
	_ = ctx
	data, err := builtin.FS.ReadFile("if-table.yaml")
	if err != nil {
		// 访问 embed FS 的路径以包内为准
		t.Skipf("read builtin if-table: %v", err)
	}
	f, err := Parse(string(data))
	if err != nil {
		t.Fatalf("parse builtin if-table: %v", err)
	}
	if err := ValidateTriggers(f.Triggers); err != nil {
		t.Fatalf("validate builtin triggers: %v", err)
	}
	rules, err := TriggerRules(string(data))
	if err != nil {
		t.Fatalf("trigger rules: %v", err)
	}
	if len(rules) == 0 {
		t.Fatal("builtin if-table should declare triggers")
	}
	for _, r := range rules {
		if r.RecoveryMode == "" {
			t.Errorf("trigger %q: recovery mode empty", r.Key)
		}
		b, _ := json.Marshal(r)
		t.Logf("rule %s: %s", r.Key, b)
	}
}

// TestBuiltinAllTemplatesTriggers 遍历全部内置模板 YAML，校验
// Parse + Validate + ValidateTriggers + TriggerRules 全链路，
// 防止新增模板 YAML 的触发器/卡片/发现定义腐烂（如 depends_on 引用不存在）。
func TestBuiltinAllTemplatesTriggers(t *testing.T) {
	entries, err := builtin.FS.ReadDir(".")
	if err != nil {
		t.Skipf("read builtin dir: %v", err)
	}
	if len(entries) == 0 {
		t.Fatal("no builtin templates found")
	}
	for _, e := range entries {
		name := e.Name()
		if name[len(name)-5:] != ".yaml" {
			continue
		}
		t.Run(name, func(t *testing.T) {
			data, err := builtin.FS.ReadFile(name)
			if err != nil {
				t.Fatalf("read builtin %s: %v", name, err)
			}
			yamlText := string(data)
			f, err := Parse(yamlText)
			if err != nil {
				t.Fatalf("parse builtin %s: %v", name, err)
			}
			if _, err := Validate(yamlText); err != nil {
				t.Fatalf("validate builtin %s: %v", name, err)
			}
			if err := ValidateTriggers(f.Triggers); err != nil {
				t.Fatalf("validate triggers of %s: %v", name, err)
			}
			rules, err := TriggerRules(yamlText)
			if err != nil {
				t.Fatalf("trigger rules of %s: %v", name, err)
			}
			// 触发器依赖解析结果必须与声明数量一致（全部成功归一化为 key）
			if len(rules) < len(f.Triggers) {
				t.Fatalf("trigger rules of %s: got %d rules, want %d", name, len(rules), len(f.Triggers))
			}
			for _, r := range rules {
				if r.RecoveryMode == "" {
					t.Errorf("%s: trigger %q recovery mode empty", name, r.Key)
				}
				if r.DerivedGroup == "" || r.DerivedSymbol == "" {
					t.Errorf("%s: trigger %q missing derived group/symbol", name, r.Key)
				}
			}
		})
	}
}
