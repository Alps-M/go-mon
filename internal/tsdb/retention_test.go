package tsdb

import (
	"testing"
	"time"

	"go-mon/internal/domain"
)

func TestRawCutoffDays(t *testing.T) {
	cfg := RetentionConfig{RawDays: 90, FiveMinDays: 180, OneHourDays: 365, CompressionDays: 7}
	cases := []struct {
		name string
		def  *int
		want int
	}{
		{"nil 回退全局默认", nil, 90},
		{"显式配置生效", intPtr(14), 14},
		{"超过全局默认也生效（无硬上限，Zabbix override 语义）", intPtr(365), 365},
		{"非法 0 值回退默认", intPtr(0), 90},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := rawCutoffDays(domain.MetricDef{HistoryDays: tc.def}, cfg)
			if got != tc.want {
				t.Fatalf("rawCutoffDays = %d; want %d", got, tc.want)
			}
		})
	}
}

func TestDeriveRawCutoffs(t *testing.T) {
	cfg := RetentionConfig{RawDays: 90}
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	d14, d365 := 14, 365
	plans := []domain.CollectionPlan{{
		DeviceID: 1,
		Groups: []domain.MetricGroup{
			{Name: "interfaces", Metrics: []domain.MetricDef{
				{Symbol: "ifHCInOctets"},                  // 未配置 → 全局 retention job 兜底，跳过
				{Symbol: "ifInErrors", HistoryDays: &d14}, // 14 天 < 90 → per-metric 删除
				{Symbol: "keepLong", HistoryDays: &d365},  // 365 ≥ 90 → 全局兜底，跳过
			}},
		},
	}}
	cutoffs := deriveRawCutoffs(plans, cfg, now)
	if len(cutoffs) != 1 {
		t.Fatalf("cutoff count = %d; want 1（仅显式配置且小于全局默认的指标）", len(cutoffs))
	}
	c14, ok := cutoffs["d1/interfaces/ifInErrors/"]
	if !ok || !c14.Equal(now.AddDate(0, 0, -14)) {
		t.Fatalf("14d cutoff = %v ok=%v; want %v", c14, ok, now.AddDate(0, 0, -14))
	}
}

func TestDaysToMicros(t *testing.T) {
	if got, want := daysToMicros(7), int64(7*86400)*int64(time.Microsecond); got != want {
		t.Fatalf("daysToMicros(7) = %d; want %d", got, want)
	}
	if got, want := daysInterval(90), "90 days"; got != want {
		t.Fatalf("daysInterval(90) = %q; want %q", got, want)
	}
}

func TestIsSpike(t *testing.T) {
	// 平稳邻域（值 ~1e3）中的大幅尖峰 → 命中。
	neighbor := make([]rpoint, 5)
	for i := range neighbor {
		neighbor[i] = rpoint{off: int64(i), ts: int64(i), v: 1000}
	}
	if !isSpike(neighbor, 1e6) {
		t.Fatal("30x median + floor spike should be detected")
	}
	if isSpike(neighbor, 2000) {
		t.Fatal("2x median fluctuation should pass")
	}
	// 低于底噪不做判定。
	if isSpike(neighbor, 1e4) {
		t.Fatal("value below floor must not be flagged")
	}
	// 邻域为空不做判定。
	if isSpike(nil, 1e9) {
		t.Fatal("empty neighborhood must not be flagged")
	}
}

func intPtr(v int) *int { return &v }
