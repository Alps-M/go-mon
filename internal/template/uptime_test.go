package template

import "testing"

func TestValidateUptimeCard(t *testing.T) {
	base := `template: t
name: T
metric_groups:
  - name: sys
    interval: 60s
    metrics:
      - symbol: sysUpTime
        oid: .1.3.6.1.2.1.1.3
`
	valid := base + `cards:
  - name: 在线热图
    type: uptime
    days: 7
`
	if _, err := Validate(valid); err != nil {
		t.Fatalf("valid uptime card rejected: %v", err)
	}

	invalidDays := base + `cards:
  - name: 在线热图
    type: uptime
    days: 3
`
	if _, err := Validate(invalidDays); err == nil {
		t.Fatal("uptime card with days=3 must be rejected")
	}

	// 无 days：默认窗（后端按 90 处理）应通过。
	defaultDays := base + `cards:
  - name: 在线热图
    type: uptime
`
	if _, err := Validate(defaultDays); err != nil {
		t.Fatalf("uptime card without days rejected: %v", err)
	}
}
