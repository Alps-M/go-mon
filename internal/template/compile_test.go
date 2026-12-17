package template

import (
	"testing"
	"time"

	"go-mon/internal/domain"
	"go-mon/internal/template/builtin"
)

// TestBuiltinTemplatesCompile 确保内置模板全部合法且可编译。
// 内置模板引用全局宏（{$IF_TABLE} 等），用与 SeedBuiltinGlobalVars 一致的宏集验证展开。
func TestBuiltinTemplatesCompile(t *testing.T) {
	entries, err := builtin.FS.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 2 {
		t.Fatalf("expected at least 2 builtin templates, got %d", len(entries))
	}
	vars := domain.GlobalVars{
		Macros: map[string]string{
			"SNMP_MIB2":  ".1.3.6.1.2.1",
			"IF_TABLE":   ".1.3.6.1.2.1.2.2",
			"IF_XTABLE":  ".1.3.6.1.2.1.31.1.1.1",
			"ENTITY_MIB": ".1.3.6.1.2.1.47",
			"SNMP_PORT":  "161",
		},
		Regexes: map[string]domain.GlobalRegexDef{
			"nullif": {Subs: []domain.RegexSubExpr{{Type: domain.RegexTypeTrue, Expression: `(?i)^(null|lo)[0-9]*$`}}},
			"network-interfaces-discovery": {Subs: []domain.RegexSubExpr{
				{Type: domain.RegexTypeFalse, Expression: `^(lo|LoopBack|InLoopBack|null|NULL)[0-9.]*$`},
				{Type: domain.RegexTypeFalse, Expression: `^(vlanif|Vlanif|Vlan-interface)[0-9]+$`},
				{Type: domain.RegexTypeFalse, Expression: `^(meth|Meth|mgmt|M-GigabitEthernet)[0-9.]*$`},
				{Type: domain.RegexTypeFalse, Expression: `^(tunnel|Tunnel|dialer|Dialer|Wlan-Bss|Register-Tunnel)[0-9]*$`},
			}},
		},
	}
	for _, entry := range entries {
		yamlText, err := builtin.FS.ReadFile(entry.Name())
		if err != nil {
			t.Fatal(err)
		}
		device := domain.Device{
			ID:          1,
			Name:        "test-sw",
			Host:        "127.0.0.1",
			Port:        161,
			Auth:        domain.SNMPAuth{Version: domain.SNMPVersion2c, Community: "public"},
			TemplateIDs: []int64{1},
		}
		tpl := domain.Template{ID: 1, Name: entry.Name(), Yaml: string(yamlText)}
		plan, err := Compile(device, []domain.Template{tpl}, []domain.Template{tpl}, "public", vars)
		if err != nil {
			t.Fatalf("compile %s: %v", entry.Name(), err)
		}
		if len(plan.Groups) == 0 {
			t.Fatalf("%s produced no groups", entry.Name())
		}
		// 展开后 OID 不应残留 {$...} 宏引用
		for _, g := range plan.Groups {
			for _, d := range g.Discovery {
				if containsMacroRef(d.OID) {
					t.Fatalf("%s: discovery %s oid not expanded: %q", entry.Name(), d.Macro, d.OID)
				}
			}
			for _, m := range g.Metrics {
				if containsMacroRef(m.OID) {
					t.Fatalf("%s: metric %s oid not expanded: %q", entry.Name(), m.Symbol, m.OID)
				}
			}
			if g.Filter != nil {
				for _, f := range g.Filter.Exclude {
					if containsMacroRef(f.Regex) {
						t.Fatalf("%s: exclude regex not expanded: %q", entry.Name(), f.Regex)
					}
				}
			}
		}
	}
}

// containsMacroRef 检查字符串是否残留 {$X} 宏引用或 @name 正则引用
// （测试 vars 与 SeedBuiltinGlobalVars 一致，任何残留都意味着未定义引用或展开缺陷）。
func containsMacroRef(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '@' && i+1 < len(s) && isLowerLetter(s[i+1]) {
			return true
		}
		if s[i] == '{' && i+1 < len(s) && s[i+1] == '$' {
			return true
		}
	}
	return false
}

func isLowerLetter(c byte) bool { return c >= 'a' && c <= 'z' }

func TestCompileInterfaceGroup(t *testing.T) {
	ifTableYAML, err := builtin.FS.ReadFile("if-table.yaml")
	if err != nil {
		t.Fatal(err)
	}
	device := domain.Device{
		ID:   7,
		Name: "sw",
		Host: "10.0.0.1",
		Port: 161,
		Auth: domain.SNMPAuth{Version: domain.SNMPVersion2c, Community: "public"},
	}
	plan, err := Compile(device, []domain.Template{
		{Name: "if-table", Yaml: string(ifTableYAML)},
	}, []domain.Template{{Name: "if-table", Yaml: string(ifTableYAML)}}, "public", domain.GlobalVars{})
	if err != nil {
		t.Fatal(err)
	}
	if plan.DeviceID != 7 || plan.Host != "10.0.0.1" || plan.Auth.Community != "public" {
		t.Fatalf("plan header mismatch: %+v", plan)
	}
	var iface *domain.MetricGroup
	for i := range plan.Groups {
		if plan.Groups[i].Name == "interfaces" {
			iface = &plan.Groups[i]
		}
	}
	if iface == nil {
		t.Fatal("interfaces group missing")
	}
	interval, err := iface.ParsedInterval()
	if err != nil || interval != time.Minute {
		t.Fatalf("interfaces interval = %v, err = %v", interval, err)
	}
	var hcIn *domain.MetricDef
	for i := range iface.Metrics {
		if iface.Metrics[i].Symbol == "ifHCInOctets" {
			hcIn = &iface.Metrics[i]
		}
	}
	if hcIn == nil || len(hcIn.Processing) != 2 {
		t.Fatalf("ifHCInOctets processing steps = %+v", hcIn)
	}
	if iface.Filter == nil || len(iface.Filter.Exclude) == 0 {
		t.Fatal("interfaces filter missing")
	}
}

func TestCompileRejectsDuplicateGroup(t *testing.T) {
	device := domain.Device{Name: "sw", Auth: domain.SNMPAuth{Version: domain.SNMPVersion2c}}
	tpl := domain.Template{Yaml: `
template: dup
metric_groups:
  - name: x
    metrics:
      - { symbol: a, oid: .1.2.3, type: gauge }
  - name: x
    metrics:
      - { symbol: b, oid: .1.2.4, type: gauge }
`}
	if _, err := Compile(device, []domain.Template{tpl}, []domain.Template{tpl}, "public", domain.GlobalVars{}); err == nil {
		t.Fatal("duplicate group must fail")
	}
}

func TestScalarOID(t *testing.T) {
	if got := domain.ScalarOID("1.3.6.1.2.1.1.5"); got != ".1.3.6.1.2.1.1.5.0" {
		t.Fatalf("ScalarOID = %q", got)
	}
	if got := domain.NormalizeOID("1.3.6.1.2"); got != ".1.3.6.1.2" {
		t.Fatalf("NormalizeOID = %q", got)
	}
}
