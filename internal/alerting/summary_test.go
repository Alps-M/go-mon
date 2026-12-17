package alerting

import (
	"strings"
	"testing"

	"go-mon/internal/domain"
)

// TestSummaryItem 验证风暴聚合摘要的构造规则（F-4）。
func TestSummaryItem(t *testing.T) {
	ch := domain.AlertChannel{ID: 7, Name: "钉钉群", Type: domain.ChannelTypeDingTalk}
	mk := func(rule, dev, sev string) notifyItem {
		return notifyItem{ch: ch, payload: domain.AlertPayload{
			RuleName: rule, DeviceName: dev, Severity: sev, Scene: domain.AlertSceneProblem,
			MessageTitle: rule + " 触发", MessageBody: "设备 " + dev + " 指标超限",
			SeriesKey: "interfaces/ifHCInOctets/dev-1/x", Points: []domain.AlertPoint{{TS: 1, V: 1}},
		}}
	}
	items := []notifyItem{
		mk("CPU 过高", "router-1", "critical"),
		mk("内存过高", "switch-2", "high"),
		mk("流量过高", "ap-3", "warning"),
	}
	sum := summaryItem(ch, items)
	if sum.ch.ID != ch.ID {
		t.Fatalf("summary channel = %d, want %d", sum.ch.ID, ch.ID)
	}
	if sum.payload.MessageTitle != "告警汇总（3 条）" {
		t.Fatalf("summary title = %q", sum.payload.MessageTitle)
	}
	body := sum.payload.MessageBody
	// 首条完整内容 + 其余条目简行（规则名 — 设备名 [级别]）。
	for _, want := range []string{"CPU 过高 触发", "设备 router-1 指标超限", "内存过高 — switch-2 [high]", "流量过高 — ap-3 [warning]"} {
		if !strings.Contains(body, want) {
			t.Fatalf("summary body missing %q, got:\n%s", want, body)
		}
	}
	// 摘要不附图且无单一 series。
	if len(sum.payload.Points) != 0 {
		t.Fatal("summary should not attach graph points")
	}
	if sum.payload.SeriesKey != "" {
		t.Fatalf("summary series key = %q, want empty", sum.payload.SeriesKey)
	}

	// 单条时标题仍为汇总（调用方保证阈值≥2 才进 summaryItem；此处验证边界）。
	single := summaryItem(ch, items[:1])
	if single.payload.MessageTitle != "告警汇总（1 条）" {
		t.Fatalf("single summary title = %q", single.payload.MessageTitle)
	}

	// 超长正文截断（4000 rune 上限 + 省略号）。
	long := mk("很长的规则名", "dev", "info")
	long.payload.MessageBody = strings.Repeat("长", 6000)
	trunc := summaryItem(ch, []notifyItem{long})
	if got := len([]rune(trunc.payload.MessageBody)); got > 4002 { // 4000 rune 上限 + \n + …
		t.Fatalf("truncated body runes = %d, want <= 4002", got)
	}
	if !strings.HasSuffix(trunc.payload.MessageBody, "\n…") {
		t.Fatal("truncated body should end with ellipsis")
	}
}
