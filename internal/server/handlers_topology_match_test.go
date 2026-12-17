package server

import (
	"testing"

	"go-mon/internal/storage"
)

// TestMatchCurrentValue 覆盖拓扑/展示宏统一的系列键三级回退匹配
// （与总览仪表盘 findSeries 同语义）：① 指标/实例 ② 组/指标[/实例] ③ 纯指标。
func TestMatchCurrentValue(t *testing.T) {
	cvs := []storage.CurrentValue{
		{SeriesKey: "d9/system/sysUptime"},
		{SeriesKey: "d9/interfaces/ifHCInOctets/3"},
		{SeriesKey: "d9/interfaces/ifHCInOctets/7"},
		{SeriesKey: "d9/ospf/NbrCount"},
	}
	lookup := func(metric string) *storage.CurrentValue {
		return matchCurrentValue(cvs, 9, metric)
	}
	mustKey := func(cv *storage.CurrentValue, hit string) {
		t.Helper()
		if cv == nil {
			t.Fatalf("expect hit %q, got nil", hit)
		}
		if cv.SeriesKey != hit {
			t.Fatalf("got %q, want %q", cv.SeriesKey, hit)
		}
	}

	// ① 指标/实例（无实例系列退化为纯指标）
	mustKey(lookup("sysUptime"), "d9/system/sysUptime")
	mustKey(lookup("ifHCInOctets/3"), "d9/interfaces/ifHCInOctets/3")
	// ② 组/指标[/实例] 全写
	mustKey(lookup("system/sysUptime"), "d9/system/sysUptime")
	mustKey(lookup("interfaces/ifHCInOctets/7"), "d9/interfaces/ifHCInOctets/7")
	mustKey(lookup("ospf/NbrCount"), "d9/ospf/NbrCount")
	// ③ 纯指标（带实例系列的裸 symbol，命中首个）
	mustKey(lookup("ifHCInOctets"), "d9/interfaces/ifHCInOctets/3")
	// 未命中
	if cv := lookup("no/such/metric"); cv != nil {
		t.Fatalf("expect nil for unknown metric, got %q", cv.SeriesKey)
	}
	// 其他设备前缀不参与匹配
	if cv := matchCurrentValue(cvs, 10, "sysUptime"); cv != nil {
		t.Fatalf("expect nil for other device, got %q", cv.SeriesKey)
	}
}
