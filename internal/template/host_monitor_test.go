package template

import (
	"testing"

	_ "embed"
)

//go:embed builtin/host-monitor.yaml
var hostYAML string

// TestBuiltinHostMonitorTemplate 保证内置主机模板随发布可解析可校验：
// kind=host、七组指标、全套卡片与触发器（主机设备模板化的回归线）。
func TestBuiltinHostMonitorTemplate(t *testing.T) {
	f, err := Validate(hostYAML)
	if err != nil {
		t.Fatalf("validate host-monitor: %v", err)
	}
	if f.Kind != KindHost {
		t.Fatalf("kind = %q, want host", f.Kind)
	}
	if len(f.Groups) != 7 || len(f.Cards) != 14 || len(f.Triggers) != 5 {
		t.Fatalf("unexpected shape: groups=%d cards=%d triggers=%d", len(f.Groups), len(f.Cards), len(f.Triggers))
	}
	// 系列注册表：新组的伪 OID 段与卡片引用组必须存在（防手误漂移）。
	wantGroups := map[string]bool{"host": true, "host_fs": true, "host_io": true,
		"host_net": true, "host_sensors": true, "host_process": true, "host_docker": true}
	for _, g := range f.Groups {
		if !wantGroups[g.Name] {
			t.Fatalf("unexpected group %q", g.Name)
		}
	}
	if len(wantGroups) != len(f.Groups) {
		t.Fatalf("groups incomplete: %v", f.Groups)
	}
}
