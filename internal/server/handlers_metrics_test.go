package server

import (
	"strings"
	"testing"
)

// TestCleanMetricKeys 验证批量查询 keys 清洗：trim/去空/去重/设备前缀校验。
func TestCleanMetricKeys(t *testing.T) {
	clean, err := cleanMetricKeys(138, []string{
		" d138/wlan/RSSI/1.2.3.4 ",
		"d138/wlan/RSSI/1.2.3.4", // 重复去重
		"",                       // 空串跳过
		"   ",                    // 空白跳过
		"d138/system/sysUptime",
	})
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	want := []string{"d138/wlan/RSSI/1.2.3.4", "d138/system/sysUptime"}
	if len(clean) != len(want) {
		t.Fatalf("clean = %v, want %v", clean, want)
	}
	for i := range want {
		if clean[i] != want[i] {
			t.Fatalf("clean[%d] = %q, want %q", i, clean[i], want[i])
		}
	}

	// 跨设备 key 报错
	if _, err := cleanMetricKeys(138, []string{"d139/system/sysUptime"}); err == nil || !strings.Contains(err.Error(), "does not belong") {
		t.Fatalf("cross-device key err = %v, want 'does not belong'", err)
	}
	// 无设备前缀报错
	if _, err := cleanMetricKeys(138, []string{"wlan/RSSI/1.2.3.4"}); err == nil {
		t.Fatal("prefix-less key should error")
	}
	// 全空输入：返回空列表不报错（required 校验由调用方负责）
	clean, err = cleanMetricKeys(138, []string{"", "   "})
	if err != nil || len(clean) != 0 {
		t.Fatalf("all-empty input: clean=%v err=%v, want empty/nil", clean, err)
	}
}

// TestClampMaxPoints 验证单 key 最大点数钳制：[1,4000] 之外回退默认 600。
func TestClampMaxPoints(t *testing.T) {
	cases := []struct {
		in   int
		want int
	}{
		{0, 600}, {-5, 600}, {4001, 600},
		{1, 1}, {600, 600}, {4000, 4000},
	}
	for _, c := range cases {
		if got := clampMaxPoints(c.in); got != c.want {
			t.Fatalf("clampMaxPoints(%d) = %d, want %d", c.in, got, c.want)
		}
	}
}
