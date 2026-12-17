package server

// report_schedule_test.go：scheduleDue 锚点判定纯函数单测（F-6）。
// 覆盖：锚点前不到期、当日到期、已跑不重发、跨日补跑、weekly 星期回退、
// 首次运行（lastRun 零值）宕机恢复补跑。

import (
	"testing"
	"time"
)

func at(weekday, hour, minute int) time.Time {
	// 以 2026-11-09（周一）为基准构造测试时刻（本地时区）。
	base := time.Date(2026, 11, 9, 0, 0, 0, 0, time.Local)
	return base.AddDate(0, 0, weekday).Add(time.Duration(hour)*time.Hour + time.Duration(minute)*time.Minute)
}

func TestScheduleDue(t *testing.T) {
	cases := []struct {
		name    string
		now     time.Time
		lastRun time.Time
		freq    string
		dow     int
		hour    int
		minute  int
		want    bool
	}{
		{"锚点前不到期", at(0, 7, 59), time.Time{}, "daily", 1, 8, 0, false},
		{"锚点整点到期", at(0, 8, 0), time.Time{}, "daily", 1, 8, 0, true},
		{"锚点后到期", at(0, 9, 30), time.Time{}, "daily", 1, 8, 0, true},
		{"当日已跑不重发", at(0, 9, 0), at(0, 8, 0), "daily", 1, 8, 0, false},
		{"次日到点再触发", at(1, 8, 1), at(0, 8, 0), "daily", 1, 8, 0, true},
		{"宕机恢复补跑（昨日锚点未跑）", at(1, 2, 0), at(0, 8, 0), "daily", 1, 8, 0, false},
		{"weekly 同日到点", at(2, 8, 0), time.Time{}, "weekly", 2, 8, 0, true}, // 周三=基准+2
		{"weekly 已跑不重发", at(2, 10, 0), at(2, 8, 0), "weekly", 2, 8, 0, false},
		{"weekly 下周同 weekday 到点", at(9, 8, 5), at(2, 8, 0), "weekly", 2, 8, 0, true},
		{"weekly 错过锚点后补跑（零值 lastRun）", at(3, 8, 0), time.Time{}, "weekly", 2, 8, 0, true}, // 周四 08:00 > 周二锚点：宕机恢复补一次
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := scheduleDue(c.now, c.lastRun, c.freq, c.dow, c.hour, c.minute); got != c.want {
				t.Fatalf("scheduleDue(now=%s, lastRun=%s, %s, dow=%d, %02d:%02d) = %v, want %v",
					c.now, c.lastRun, c.freq, c.dow, c.hour, c.minute, got, c.want)
			}
		})
	}
}
