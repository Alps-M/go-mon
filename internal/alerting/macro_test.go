package alerting

// macro_test.go：Zabbix 风格消息宏展开单测。

import (
	"strings"
	"testing"
	"time"

	"go-mon/internal/domain"
)

func macroTestPayload() domain.AlertPayload {
	v := 95.2
	ts := time.Date(2026, 10, 18, 9, 30, 5, 0, time.UTC)
	return domain.AlertPayload{
		RuleName:   "接口利用率过高",
		Severity:   domain.AlertSeverityHigh,
		State:      domain.AlertStateFiring,
		DeviceName: "ZL-MSR3620-2F-GW",
		DeviceHost: "192.168.1.1",
		DeviceID:   7,
		GroupName:  "interfaces",
		SeriesKey:  "d7/interfaces/ifInUtilPct/3",
		Instance:   "GigabitEthernet0/0/0",
		Value:      &v,
		Threshold:  80,
		Operator:   domain.AlertOpGT,
		Timestamp:  ts,
		Duration:   "5m0s",
		GraphURL:   "https://mon.example.com/devices/7",
	}
}

func TestExpandMacrosAll(t *testing.T) {
	p := macroTestPayload()
	tpl := "{{TRIGGER.NAME}}|{{EVENT.SEVERITY}}|{{EVENT.NSEVERITY}}|{{EVENT.STATUS}}|{{EVENT.AGE}}|{{EVENT.DURATION}}|" +
		"{{EVENT.DATE}}|{{EVENT.TIME}}|{{HOST.NAME}}|{{HOST.IP}}|{{HOST.ID}}|" +
		"{{ITEM.NAME}}|{{ITEM.KEY}}|{{ITEM.VALUE}}|{{ITEM.LASTVALUE}}|" +
		"{{TRIGGER.THRESHOLD}}|{{TRIGGER.OPERATOR}}|{{EVENT.GRAPHURL}}"
	got := ExpandMacros(tpl, p)
	want := "接口利用率过高|HIGH|4|PROBLEM|5m0s|5m0s|" +
		"2026-10-18|09:30:05|ZL-MSR3620-2F-GW (192.168.1.1)|192.168.1.1|7|" +
		"GigabitEthernet0/0/0|d7/interfaces/ifInUtilPct/3|95.20|95.20|" +
		"80|gt|https://mon.example.com/devices/7"
	if got != want {
		t.Fatalf("ExpandMacros:\n got  %s\n want %s", got, want)
	}
}

func TestExpandMacrosResolved(t *testing.T) {
	p := macroTestPayload()
	p.State = domain.AlertStateResolved
	if got := ExpandMacros("{{EVENT.STATUS}}", p); got != "RESOLVED" {
		t.Fatalf("resolved 状态 = %q, want RESOLVED", got)
	}
}

func TestExpandMacrosNilValue(t *testing.T) {
	p := macroTestPayload()
	p.Value = nil
	got := ExpandMacros("{{ITEM.VALUE}}|{{ITEM.LASTVALUE}}", p)
	if got != "-|-" {
		t.Fatalf("无值时应显示占位符，got %q", got)
	}
}

func TestExpandMacrosUnknownKept(t *testing.T) {
	p := macroTestPayload()
	got := ExpandMacros("前缀 {{NO_SUCH_MACRO}} 后缀", p)
	if got != "前缀 {{NO_SUCH_MACRO}} 后缀" {
		t.Fatalf("未定义宏应保留原文，got %q", got)
	}
}

func TestExpandMacrosPlainText(t *testing.T) {
	p := macroTestPayload()
	for _, in := range []string{"", "纯文本无宏", "单花括号 {X} 不动"} {
		if got := ExpandMacros(in, p); got != in {
			t.Fatalf("ExpandMacros(%q) = %q", in, got)
		}
	}
}

func TestExpandMacrosTrimmedName(t *testing.T) {
	p := macroTestPayload()
	// 宏名两侧空白应容忍（用户手写模板常见）
	if got := ExpandMacros("{{ ITEM.VALUE }}", p); got != "95.20" {
		t.Fatalf("带空格宏名 = %q", got)
	}
}

func TestRenderMessageDefaults(t *testing.T) {
	p := macroTestPayload()
	title, body := RenderMessage("", "", p)
	if !strings.Contains(title, "PROBLEM") || !strings.Contains(title, "接口利用率过高") {
		t.Fatalf("默认标题 = %q", title)
	}
	for _, want := range []string{"严重级别: HIGH", "设备: ZL-MSR3620-2F-GW", "当前值: 95.20", "图表: https://mon.example.com/devices/7"} {
		if !strings.Contains(body, want) {
			t.Fatalf("默认正文缺少 %q\n%s", want, body)
		}
	}
}

func TestRenderMessageCustom(t *testing.T) {
	p := macroTestPayload()
	title, body := RenderMessage("自定义 {{HOST.NAME}}", "值 {{ITEM.VALUE}}", p)
	if title != "自定义 ZL-MSR3620-2F-GW (192.168.1.1)" {
		t.Fatalf("自定义标题 = %q", title)
	}
	if body != "值 95.20" {
		t.Fatalf("自定义正文 = %q", body)
	}
}
