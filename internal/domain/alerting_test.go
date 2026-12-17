package domain

import (
	"testing"
	"time"
)

// maintenanceAt 构造一个从 start 起持续 dur 的静默窗口。
func maintenanceAt(start time.Time, dur time.Duration, mode string, until *time.Time) AlertMaintenance {
	return AlertMaintenance{
		StartAt:     start,
		EndAt:       start.Add(dur),
		RepeatMode:  mode,
		RepeatUntil: until,
	}
}

// TestMaintenanceActive 覆盖一次性窗口与 daily/weekly 循环窗口的锚点判定。
func TestMaintenanceActive(t *testing.T) {
	// 固定基准：2026-11-12（周四）10:00 本地时间。
	now := time.Date(2026, 11, 12, 10, 0, 0, 0, time.Local)

	t.Run("一次性窗口", func(t *testing.T) {
		// 窗口 08:00~09:00（已结束）→ 不静默。
		m := maintenanceAt(now.Add(-2*time.Hour), time.Hour, "", nil)
		if MaintenanceActive(m, now) {
			t.Fatal("ended one-shot window should not be active")
		}
		// 窗口 09:30~10:30（进行中）→ 静默。
		m = maintenanceAt(now.Add(-30*time.Minute), time.Hour, "", nil)
		if !MaintenanceActive(m, now) {
			t.Fatal("ongoing one-shot window should be active")
		}
		// 窗口未开始 → 不静默。
		m = maintenanceAt(now.Add(time.Hour), time.Hour, "", nil)
		if MaintenanceActive(m, now) {
			t.Fatal("future one-shot window should not be active")
		}
	})

	t.Run("daily 循环", func(t *testing.T) {
		// 模板窗口：昨天 09:00~09:30，每天重复。
		tplStart := time.Date(2026, 11, 11, 9, 0, 0, 0, time.Local)
		m := maintenanceAt(tplStart, 30*time.Minute, MaintRepeatDaily, nil)
		if MaintenanceActive(m, now) { // now=10:00，今日窗口 09:00~09:30 已过
			t.Fatal("daily window outside today's span should not be active")
		}
		// now 取今天 09:15 → 今日锚点（09:00）进行中 → 静默。
		if !MaintenanceActive(m, time.Date(2026, 11, 12, 9, 15, 0, 0, time.Local)) {
			t.Fatal("daily window inside today's span should be active")
		}
		// now 取今天 08:45 → 回退昨日锚点（11-11 09:00~09:30）已过 → 不静默。
		if MaintenanceActive(m, time.Date(2026, 11, 12, 8, 45, 0, 0, time.Local)) {
			t.Fatal("daily window before today's anchor should not be active")
		}
		// now 取今天 09:15 + repeat_until 昨天 → 循环停止 → 不静默。
		until := time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local)
		m.RepeatUntil = &until
		if MaintenanceActive(m, time.Date(2026, 11, 12, 9, 15, 0, 0, time.Local)) {
			t.Fatal("daily window past repeat_until should not be active")
		}
	})

	t.Run("weekly 循环", func(t *testing.T) {
		// 模板窗口：上周四（11-05）09:00~02:00 时长 2h，每周四重复。
		tplStart := time.Date(2026, 11, 5, 9, 0, 0, 0, time.Local)
		m := maintenanceAt(tplStart, 2*time.Hour, MaintRepeatWeekly, nil)
		// now=周四 10:00 → 本周锚点（今天 09:00）进行中 → 静默。
		if !MaintenanceActive(m, now) {
			t.Fatal("weekly window inside this week's span should be active")
		}
		// now=周五 10:00 → 回退到周四锚点（11-12 09:00~11:00）已过 → 不静默。
		fri := time.Date(2026, 11, 13, 10, 0, 0, 0, time.Local)
		if MaintenanceActive(m, fri) {
			t.Fatal("weekly window outside span should not be active")
		}
		// now=周三 10:00 → 回退上周四锚点（11-05 09:00~11:00）已过 → 不静默。
		wed := time.Date(2026, 11, 11, 10, 0, 0, 0, time.Local)
		if MaintenanceActive(m, wed) {
			t.Fatal("weekly window before anchor (prev week) should not be active")
		}
	})

	t.Run("边界与异常", func(t *testing.T) {
		// 时长为 0 的循环窗口 → 永不静默。
		m := maintenanceAt(now.Add(-time.Hour), 0, MaintRepeatDaily, nil)
		if MaintenanceActive(m, now) {
			t.Fatal("zero-length repeat window should not be active")
		}
		// 未知 repeat 模式 → 不静默（防脏数据放行）。
		m = maintenanceAt(now.Add(-time.Hour), time.Hour, "monthly", nil)
		if MaintenanceActive(m, now) {
			t.Fatal("unknown repeat mode should not be active")
		}
		// 循环窗口的首次开始之前 → 不静默。
		m = maintenanceAt(now.Add(time.Hour), time.Hour, MaintRepeatDaily, nil)
		if MaintenanceActive(m, now) {
			t.Fatal("repeat window before its first start should not be active")
		}
	})
}
