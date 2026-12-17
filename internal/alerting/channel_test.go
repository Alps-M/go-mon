package alerting

// channel_test.go：通知渠道适配器单测（httptest 模拟接收端）。
// 覆盖 webhook/钉钉/飞书/企微的请求格式、钉钉加签、错误路径与步骤日志。

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go-mon/internal/domain"
)

func testPayload() domain.AlertPayload {
	v := 95.2
	return domain.AlertPayload{
		RuleName:   "接口利用率过高",
		Severity:   domain.AlertSeverityHigh,
		State:      domain.AlertStateFiring,
		DeviceName: "ZL-MSR3620-2F-GW",
		DeviceHost: "192.168.1.1",
		SeriesKey:  "d7/interfaces/ifInUtilPct/3",
		Instance:   "GigabitEthernet0/0/0",
		Value:      &v,
		Threshold:  80,
		Operator:   domain.AlertOpGT,
		Timestamp:  time.Now(),
		Summary:    "接口利用率过高",
	}
}

func TestWebhookSender(t *testing.T) {
	var gotBody domain.AlertPayload
	var gotCT string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCT = r.Header.Get("Content-Type")
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &gotBody)
		w.WriteHeader(200)
	}))
	defer srv.Close()

	ch := domain.AlertChannel{Name: "hook", Type: domain.ChannelTypeWebhook, Enabled: true,
		Config: domain.ChannelConfig{"url": srv.URL}}
	if err := SendChannel(context.Background(), ch, testPayload()); err != nil {
		t.Fatalf("webhook send: %v", err)
	}
	if gotCT != "application/json" {
		t.Fatalf("Content-Type = %q", gotCT)
	}
	if gotBody.RuleName != "接口利用率过高" || gotBody.State != domain.AlertStateFiring || gotBody.Value == nil || *gotBody.Value != 95.2 {
		t.Fatalf("webhook payload 不完整: %+v", gotBody)
	}
}

func TestWebhookSenderMissingURL(t *testing.T) {
	ch := domain.AlertChannel{Name: "hook", Type: domain.ChannelTypeWebhook, Config: domain.ChannelConfig{}}
	if err := SendChannel(context.Background(), ch, testPayload()); err == nil || !strings.Contains(err.Error(), "missing url") {
		t.Fatalf("缺 url 应报错，got %v", err)
	}
}

func TestChannelHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		io.WriteString(w, "boom")
	}))
	defer srv.Close()
	ch := domain.AlertChannel{Name: "hook", Type: domain.ChannelTypeWebhook, Config: domain.ChannelConfig{"url": srv.URL}}
	if err := SendChannel(context.Background(), ch, testPayload()); err == nil || !strings.Contains(err.Error(), "500") {
		t.Fatalf("500 应报错，got %v", err)
	}
}

func TestUnknownChannelType(t *testing.T) {
	ch := domain.AlertChannel{Name: "x", Type: "carrier-pigeon", Config: domain.ChannelConfig{"url": "http://x"}}
	if err := SendChannel(context.Background(), ch, testPayload()); err == nil || !strings.Contains(err.Error(), "unknown channel type") {
		t.Fatalf("未知渠道类型应报错，got %v", err)
	}
}

func TestDingTalkSenderWithSecret(t *testing.T) {
	const secret = "SECtest"
	var gotTs, gotSign string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// RawQuery 原文解析（Query().Get 会把 base64 中的 '+' 解码成空格）
		for _, kv := range strings.Split(r.URL.RawQuery, "&") {
			parts := strings.SplitN(kv, "=", 2)
			if len(parts) != 2 {
				continue
			}
			switch parts[0] {
			case "timestamp":
				gotTs = parts[1]
			case "sign":
				gotSign = parts[1]
			}
		}
		b, _ := io.ReadAll(r.Body)
		json.Unmarshal(b, &gotBody)
		w.WriteHeader(200)
	}))
	defer srv.Close()

	ch := domain.AlertChannel{Name: "ding", Type: domain.ChannelTypeDingTalk, Enabled: true,
		Config: domain.ChannelConfig{"url": srv.URL, "secret": secret, "at": []any{"13800000000"}}}
	var steps []string
	if err := SendChannelVerbose(context.Background(), ch, testPayload(), func(s string) { steps = append(steps, s) }); err != nil {
		t.Fatalf("dingtalk send: %v", err)
	}

	// URL 应带 timestamp 与 sign 参数，签名 = base64(hmac-sha256(secret, "ts\nsecret"))
	if gotTs == "" || gotSign == "" {
		t.Fatalf("缺少加签参数")
	}
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(gotTs + "\n" + secret))
	wantSign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
	if gotSign != wantSign {
		t.Fatalf("签名不符: got %q want %q", gotSign, wantSign)
	}
	// 消息体：markdown 格式（标题+正文，链接可点）、正文含 @手机号、at.atMobiles
	if gotBody["msgtype"] != "markdown" {
		t.Fatalf("msgtype = %v", gotBody["msgtype"])
	}
	md := gotBody["markdown"].(map[string]any)
	if md["title"] != "接口利用率过高" {
		t.Fatalf("markdown title = %v", md["title"])
	}
	text := md["text"].(string)
	if !strings.Contains(text, "接口利用率过高") || !strings.Contains(text, "95.2") || !strings.Contains(text, "@13800000000") {
		t.Fatalf("钉钉消息内容缺少关键信息:\n%s", text)
	}
	if !strings.Contains(text, "**") {
		t.Fatalf("markdown 首行应加粗:\n%s", text)
	}
	at := gotBody["at"].(map[string]any)["atMobiles"].([]any)
	if len(at) != 1 || at[0] != "13800000000" {
		t.Fatalf("atMobiles = %v", at)
	}
	// 加签步骤日志
	found := false
	for _, s := range steps {
		if strings.Contains(s, "加签") {
			found = true
		}
	}
	if !found {
		t.Fatalf("缺少加签步骤日志: %v", steps)
	}
}

func TestFeishuAndWeChatFormat(t *testing.T) {
	cases := []struct {
		typ      string
		msgKey   string
		textKey  string
		wantType string
	}{
		{domain.ChannelTypeFeishu, "msg_type", "content", "text"},     // 飞书 text（不支持轻量 markdown）
		{domain.ChannelTypeWeChat, "msgtype", "markdown", "markdown"}, // 企微 markdown
	}
	for _, c := range cases {
		t.Run(c.typ, func(t *testing.T) {
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				b, _ := io.ReadAll(r.Body)
				json.Unmarshal(b, &gotBody)
				w.WriteHeader(200)
			}))
			defer srv.Close()
			ch := domain.AlertChannel{Name: c.typ, Type: c.typ, Config: domain.ChannelConfig{"url": srv.URL}}
			if err := SendChannel(context.Background(), ch, testPayload()); err != nil {
				t.Fatalf("%s send: %v", c.typ, err)
			}
			if gotBody[c.msgKey] != c.wantType {
				t.Fatalf("%s %q = %v, want %q", c.typ, c.msgKey, gotBody[c.msgKey], c.wantType)
			}
			innerRaw := gotBody[c.textKey].(map[string]any)["text"]
			if innerRaw == nil {
				innerRaw = gotBody[c.textKey].(map[string]any)["content"] // 企微 markdown 的 content 键
			}
			inner := innerRaw.(string)
			if !strings.Contains(inner, "🔥 告警触发") || !strings.Contains(inner, "GigabitEthernet0/0/0") {
				t.Fatalf("%s 消息缺关键信息:\n%s", c.typ, inner)
			}
		})
	}
}

func TestRenderMessageResolvedLabel(t *testing.T) {
	p := testPayload()
	p.State = domain.AlertStateResolved
	msg := renderMessage(p)
	if !strings.Contains(msg, "✅ 告警恢复") {
		t.Fatalf("恢复态文案缺失:\n%s", msg)
	}
}

func TestRenderMessagePrefersTemplate(t *testing.T) {
	p := testPayload()
	p.MessageTitle = "模板标题"
	p.MessageBody = "模板正文"
	msg := renderMessage(p)
	if msg != "模板标题\n模板正文" {
		t.Fatalf("应优先使用动作模板预渲染结果，got %q", msg)
	}
}

func TestEmailSenderValidation(t *testing.T) {
	ch := domain.AlertChannel{Name: "mail", Type: domain.ChannelTypeEmail, Config: domain.ChannelConfig{"smtp_host": "smtp.example.com"}}
	err := SendChannel(context.Background(), ch, testPayload())
	if err == nil || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("缺 from/to 应报错，got %v", err)
	}
}

func TestBuildAlertEmailHTMLDataTable(t *testing.T) {
	p := testPayload()
	// SummaryRows 统计表格（富文本）：实例|指标|当前|平均|最大|最小
	p.SummaryRows = [][]string{
		{"GigabitEthernet0/0/0", "ifHCInOctets", "1.6Mbps", "1.1Mbps", "13.1Mbps", "42.4Kbps"},
		{"GigabitEthernet0/0/0", "ifHCOutOctets", "538.2Kbps", "1.1Mbps", "5.8Mbps", "64.2Kbps"},
	}
	html := buildAlertEmailHTML(p, "正文", "")
	if !strings.Contains(html, "<table") || !strings.Contains(html, "538.2Kbps") || !strings.Contains(html, "实例") {
		t.Fatalf("邮件缺少统计表格:\n%s", html)
	}
	// 两行数据 + 表头 = 3 个 tr
	if rows := strings.Count(html, "<tr>"); rows != 3 {
		t.Fatalf("统计表应为表头+2 行，got %d", rows)
	}
	// 无 SummaryRows：不渲染表格
	html = buildAlertEmailHTML(testPayload(), "正文", "")
	if strings.Contains(html, "<table") {
		t.Fatalf("无统计行不应渲染表格")
	}
}

func TestBuildAlertSVG(t *testing.T) {
	p := testPayload()
	pts := []Point{{TS: 1000, V: 10}, {TS: 2000, V: 50}, {TS: 3000, V: 95.2}}
	svg := BuildAlertSVG(p, pts, 600, 220)
	for _, want := range []string{
		`<svg xmlns=`, `<polyline points=`, `fill="#3b82f6"`, // 折线主色
		`stroke-dasharray="5,4"`, // 阈值虚线（95.2 在 10..95.2*1.08 范围内）
		`<circle`, `</svg>`,
	} {
		if !strings.Contains(svg, want) {
			t.Fatalf("SVG 缺少 %q", want)
		}
	}

	// 点不足：显示「数据不足」占位
	empty := BuildAlertSVG(p, nil, 0, 0) // 宽高 0 → 默认尺寸
	if !strings.Contains(empty, "数据不足") {
		t.Fatalf("无数据应显示占位文本")
	}
	if !strings.Contains(empty, `width="600"`) {
		t.Fatalf("未应用默认宽度")
	}

	// XML 转义：标题中的 <>&" 不得破坏 SVG 结构
	p2 := testPayload()
	p2.RuleName = `规则<名>&"引号"`
	svg2 := BuildAlertSVG(p2, pts, 600, 220)
	if strings.Contains(svg2, `规则<名>`) {
		t.Fatalf("标题未转义")
	}
}
