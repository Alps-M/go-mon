package server

import "testing"

// TestSanitizeMetrics 覆盖连线多指标列表校验：空列表、空串跳过、d{id}/ 前缀剥离、非法键报错。
func TestSanitizeMetrics(t *testing.T) {
	t.Run("空列表返回空切片", func(t *testing.T) {
		out, err := sanitizeMetrics(nil)
		if err != nil || out == nil || len(out) != 0 {
			t.Fatalf("expect empty slice, got %v, err=%v", out, err)
		}
	})
	t.Run("空串项跳过", func(t *testing.T) {
		out, err := sanitizeMetrics([]string{"", "if/traffic/in", " "})
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if len(out) != 1 || out[0] != "if/traffic/in" {
			t.Fatalf("expect [if/traffic/in], got %v", out)
		}
	})
	t.Run("d{id}/ 前缀剥离", func(t *testing.T) {
		out, err := sanitizeMetrics([]string{"d12/if/traffic/in"})
		if err != nil || len(out) != 1 || out[0] != "if/traffic/in" {
			t.Fatalf("expect [if/traffic/in], got %v, err=%v", out, err)
		}
	})
	t.Run("非法键报错", func(t *testing.T) {
		for _, bad := range []string{"a//b/x", "../etc", "ok/..", "if/", "指标/if"} {
			if _, err := sanitizeMetrics([]string{"if/traffic/in", bad}); err == nil {
				t.Fatalf("expect error for %q", bad)
			}
		}
	})
	t.Run("纯指标省写合法", func(t *testing.T) {
		out, err := sanitizeMetrics([]string{"sysUptime", "ifHCInOctets/3"})
		if err != nil || len(out) != 2 || out[0] != "sysUptime" || out[1] != "ifHCInOctets/3" {
			t.Fatalf("expect [sysUptime ifHCInOctets/3], got %v, err=%v", out, err)
		}
	})
	t.Run("多元素保持顺序", func(t *testing.T) {
		out, err := sanitizeMetrics([]string{"if/traffic/in", "if/errors/in", "if/pkts/in"})
		if err != nil || len(out) != 3 || out[1] != "if/errors/in" {
			t.Fatalf("expect ordered list, got %v, err=%v", out, err)
		}
	})
}
