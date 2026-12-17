package server

import (
	"testing"
	"time"

	"go-mon/internal/tsdb"
)

// TestAggregateUptimeDays 验证按本地日聚合：日内均值、跨日排序、overall 全窗均值。
func TestAggregateUptimeDays(t *testing.T) {
	day := func(d int, h int) time.Time {
		return time.Date(2026, 10, d, h, 0, 0, 0, time.Local)
	}
	points := []tsdb.Point{
		{TS: day(1, 1), Value: 1, Valid: true},
		{TS: day(1, 2), Value: 0, Valid: true}, // 10-01：2 点均值 0.5
		{TS: day(2, 1), Value: 1, Valid: true}, // 10-02：仅 1 点
		{TS: day(2, 5), Valid: false},          // gapfill 缺口点不参与聚合
	}
	days, overall := aggregateUptimeDays(points)

	if len(days) != 2 {
		t.Fatalf("day count = %d, want 2", len(days))
	}
	if days[0].Date != "2026-10-01" || days[1].Date != "2026-10-02" {
		t.Fatalf("days not sorted: %v, %v", days[0].Date, days[1].Date)
	}
	if days[0].Rate != 0.5 || days[0].Samples != 2 {
		t.Fatalf("10-01 = rate %v samples %d, want 0.5 / 2", days[0].Rate, days[0].Samples)
	}
	if days[1].Rate != 1 || days[1].Samples != 1 {
		t.Fatalf("10-02 = rate %v samples %d, want 1 / 1", days[1].Rate, days[1].Samples)
	}
	// overall = 有数据日的日在线率等权均值 = (0.5 + 1) / 2
	if overall != 0.75 {
		t.Fatalf("overall = %v, want 0.75", overall)
	}
}

// TestWindowStart 验证预设天数的自然日历窗口映射（本地时区）。
func TestWindowStart(t *testing.T) {
	// 2026-10-11 为周日。
	now := time.Date(2026, 10, 11, 15, 30, 0, 0, time.Local)
	cases := []struct {
		days int
		want string
	}{
		{7, "2026-10-05"},  // 本周一
		{30, "2026-10-01"}, // 本月 1 日
		{90, "2026-08-01"}, // 近三个月（8-10 月）
		{180, "2026-05-01"},
		{365, "2025-11-01"}, // 近 12 个自然月（含当前月）
		{45, "2026-08-28"},  // 非预设：滚动窗口 today-44d
	}
	for _, c := range cases {
		got := windowStart(c.days, now).Format("2006-01-02")
		if got != c.want {
			t.Fatalf("windowStart(%d) = %s, want %s", c.days, got, c.want)
		}
	}
}

// TestAggregateUptimeDaysEmpty 无点时返回空列表且 overall 为 0（非 NaN）。
func TestAggregateUptimeDaysEmpty(t *testing.T) {
	days, overall := aggregateUptimeDays(nil)
	if len(days) != 0 {
		t.Fatalf("day count = %d, want 0", len(days))
	}
	if overall != 0 {
		t.Fatalf("overall = %v, want 0", overall)
	}
}
