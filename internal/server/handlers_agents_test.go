package server

import (
	"encoding/json"
	"strings"
	"testing"

	"go-mon/internal/domain"
	"go-mon/internal/storage"
	"go-mon/internal/tsdb"
)

// TestEffectiveRawDays 验证 raw 有效保存期推导（回退全局默认 / 显式配置生效，无硬上限）。
func TestEffectiveRawDays(t *testing.T) {
	cfg := tsdb.RetentionConfig{RawDays: 90}
	hd := func(d int) *int { return &d }
	cases := []struct {
		name string
		def  domain.MetricDef
		want int
	}{
		{"未配置回退全局默认", domain.MetricDef{Symbol: "ifHCInOctets"}, 90},
		{"显式配置生效", domain.MetricDef{Symbol: "sysUpTime", HistoryDays: hd(30)}, 30},
		{"超过全局默认不截断", domain.MetricDef{Symbol: "logs", HistoryDays: hd(365)}, 365},
	}
	for _, c := range cases {
		if got := effectiveRawDays(c.def, cfg); got != c.want {
			t.Errorf("%s: effectiveRawDays = %d, want %d", c.name, got, c.want)
		}
	}
}

// TestAgentListViewJSON 验证嵌入结构序列化平铺：raw 保存期字段与基础字段同级输出。
func TestAgentListViewJSON(t *testing.T) {
	mn, mx := 7, 90
	v := agentListView{
		Agent:      storage.Agent{Name: "builtin-hub", Kind: "builtin", DeviceCount: 2},
		RawMinDays: &mn,
		RawMaxDays: &mx,
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	s := string(b)
	for _, want := range []string{`"name":"builtin-hub"`, `"device_count":2`, `"raw_min_days":7`, `"raw_max_days":90`} {
		if !strings.Contains(s, want) {
			t.Fatalf("json missing %s: %s", want, s)
		}
	}
}
