// Package alerting 的 channel 适配器：各通知渠道的统一发送实现。
// 渠道类型按 domain.AlertChannel.Type 路由到对应适配器。
// 参考同类项目：Zabbix Media Type、Alertmanager Receiver、夜莺通知渠道。
package alerting

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"mime"
	"go-mon/internal/domain"
)

// Sender 是渠道适配器统一接口：各渠道实现 Send 渲染并发送告警。
type Sender interface {
	// Send 发送一条告警。firing 与 resolved 在 AlertPayload.State 区分。
	// step 可为 nil：非 nil 时发送过程各步骤（连接/认证/发送/响应）回调日志，
	// 供渠道测试回显（参考 Zabbix Media Type Test 的过程日志）。
	Send(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error
}

// senders 按 channel type 注册适配器。
var senders = map[string]Sender{
	domain.ChannelTypeWebhook:  webhookSender{},
	domain.ChannelTypeDingTalk: dingtalkSender{},
	domain.ChannelTypeFeishu:   feishuSender{},
	domain.ChannelTypeWeChat:   wechatSender{},
	domain.ChannelTypeEmail:    emailSender{},
}

// SendChannel 按 channel.Type 路由到适配器发送（无步骤日志）。
func SendChannel(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload) error {
	return SendChannelVerbose(ctx, ch, p, nil)
}

// SendChannelVerbose 按 channel.Type 路由发送并收集步骤日志（渠道测试用）。
func SendChannelVerbose(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error {
	s, ok := senders[ch.Type]
	if !ok {
		return fmt.Errorf("alerting: unknown channel type %q", ch.Type)
	}
	return s.Send(ctx, ch, p, step)
}

// renderMessage 渲染告警为多行文本消息（各文本类渠道共用）。
// 优先用动作模板预渲染的 MessageTitle/Body（Zabbix 宏展开结果），空则用内置默认格式。
func renderMessage(p domain.AlertPayload) string {
	if p.MessageTitle != "" || p.MessageBody != "" {
		title := p.MessageTitle
		if title == "" {
			title = p.RuleName
		}
		body := p.MessageBody
		if body == "" {
			body = p.Summary
		}
		return title + "\n" + body
	}
	stateLabel := map[string]string{"firing": "🔥 告警触发", "resolved": "✅ 告警恢复"}
	label := stateLabel[p.State]
	if label == "" {
		label = p.State
	}
	lines := []string{
		fmt.Sprintf("%s [%s] %s", label, strings.ToUpper(p.Severity), p.RuleName),
		p.Summary,
	}
	if p.DeviceName != "" {
		lines = append(lines, fmt.Sprintf("设备：%s (%s)", p.DeviceName, p.DeviceHost))
	}
	if p.Instance != "" {
		lines = append(lines, fmt.Sprintf("实例：%s", p.Instance))
	}
	if p.Value != nil {
		lines = append(lines, fmt.Sprintf("当前值：%s  阈值：%s %s",
			valueWithUnitStr(*p.Value, p.SeriesUnit), p.Operator, valueWithUnitStr(p.Threshold, p.SeriesUnit)))
	}
	if p.Duration != "" {
		lines = append(lines, fmt.Sprintf("持续：%s", p.Duration))
	}
	if p.GraphURL != "" {
		lines = append(lines, fmt.Sprintf("图表：%s", p.GraphURL))
	}
	lines = append(lines, fmt.Sprintf("时间：%s", p.Timestamp.Format("2006-01-02 15:04:05")))
	return strings.Join(lines, "\n")
}

// renderMarkdown 生成 markdown 版消息：首行状态加粗，链接在钉钉/企微 markdown 中可点击。
func renderMarkdown(p domain.AlertPayload) string {
	lines := strings.Split(renderMessage(p), "\n")
	if len(lines) > 0 {
		lines[0] = "**" + lines[0] + "**"
	}
	return strings.Join(lines, "\n")
}

func formatNum(v float64) string {
	if v == float64(int64(v)) {
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'f', 2, 64)
}

// ---------------------------------------------------------------------------
// webhook：通用 POST JSON
// ---------------------------------------------------------------------------

type webhookSender struct{}

func (webhookSender) Send(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error {
	url, _ := ch.Config["url"].(string)
	if url == "" {
		return fmt.Errorf("alerting: webhook channel %q missing url", ch.Name)
	}
	data, _ := json.Marshal(p)
	return httpPostJSON(ctx, url, data, step)
}

// ---------------------------------------------------------------------------
// 钉钉机器人：加签鉴权 + text 消息
// 文档：https://open.dingtalk.com/document/robots/customize-robot-security-settings
// ---------------------------------------------------------------------------

type dingtalkSender struct{}

func (dingtalkSender) Send(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error {
	baseURL, _ := ch.Config["url"].(string)
	secret, _ := ch.Config["secret"].(string)
	if baseURL == "" {
		return fmt.Errorf("alerting: dingtalk channel %q missing url", ch.Name)
	}
	url := baseURL
	if secret != "" {
		ts := time.Now().UnixMilli()
		stringToSign := fmt.Sprintf("%d\n%s", ts, secret)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(stringToSign))
		sign := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		sep := "?"
		if strings.Contains(baseURL, "?") {
			sep = "&"
		}
		url = fmt.Sprintf("%s%stimestamp=%d&sign=%s", baseURL, sep, ts, sign)
		step("HMAC-SHA256 加签完成")
	}
	// at 手机号（可选）
	atMobiles, _ := ch.Config["at"].([]any)
	var ats []string
	for _, m := range atMobiles {
		if s, ok := m.(string); ok && s != "" {
			ats = append(ats, s)
		}
	}
	mdText := renderMarkdown(p)
	if len(ats) > 0 {
		// 钉钉 markdown 消息的 @ 需正文出现 @手机号 且 at 字段同时声明
		for _, a := range ats {
			mdText += " @" + a
		}
	}
	body := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"title": p.RuleName, "text": mdText},
	}
	if len(ats) > 0 {
		body["at"] = map[string]any{"atMobiles": ats, "isAtAll": false}
	}
	data, _ := json.Marshal(body)
	return httpPostJSON(ctx, url, data, step)
}

// ---------------------------------------------------------------------------
// 飞书机器人：自定义机器人 webhook，text 消息
// ---------------------------------------------------------------------------

type feishuSender struct{}

func (feishuSender) Send(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error {
	url, _ := ch.Config["url"].(string)
	if url == "" {
		return fmt.Errorf("alerting: feishu channel %q missing url", ch.Name)
	}
	body := map[string]any{
		"msg_type": "text",
		"content":  map[string]string{"text": renderMessage(p)},
	}
	data, _ := json.Marshal(body)
	return httpPostJSON(ctx, url, data, step)
}

// ---------------------------------------------------------------------------
// 企业微信机器人：text 消息
// ---------------------------------------------------------------------------

type wechatSender struct{}

func (wechatSender) Send(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error {
	url, _ := ch.Config["url"].(string)
	if url == "" {
		return fmt.Errorf("alerting: wechat channel %q missing url", ch.Name)
	}
	body := map[string]any{
		"msgtype":  "markdown",
		"markdown": map[string]string{"content": renderMarkdown(p)},
	}
	data, _ := json.Marshal(body)
	return httpPostJSON(ctx, url, data, step)
}

// ---------------------------------------------------------------------------
// 邮件：SMTP 发送（支持隐式 SSL/465 与 STARTTLS/587，主流邮箱兼容）
// 参考 Zabbix Email media：SMTP 认证 + TLS，163/QQ 等邮箱用 465 隐式 SSL。
// ---------------------------------------------------------------------------

type emailSender struct{}

func (emailSender) Send(ctx context.Context, ch domain.AlertChannel, p domain.AlertPayload, step func(string)) error {
	host, _ := ch.Config["smtp_host"].(string)
	portF, _ := ch.Config["smtp_port"].(float64)
	port := int(portF)
	if port == 0 {
		port = 465 // 默认隐式 SSL 端口（163/QQ 主流）
	}
	user, _ := ch.Config["username"].(string)
	pass, _ := ch.Config["password"].(string)
	from, _ := ch.Config["from"].(string)
	toAny, _ := ch.Config["to"].([]any)
	var to []string
	for _, t := range toAny {
		if s, ok := t.(string); ok && s != "" {
			to = append(to, s)
		}
	}
	if host == "" || from == "" || len(to) == 0 {
		return fmt.Errorf("alerting: email channel %q missing smtp_host/from/to", ch.Name)
	}
	subject := fmt.Sprintf("[%s] %s - %s", strings.ToUpper(p.Severity), p.RuleName, p.State)
	if p.MessageTitle != "" {
		subject = p.MessageTitle
	}
	body := renderMessage(p)
	subject = mime.QEncoding.Encode("utf-8", subject)
	// 图表取数：报表路径用预渲染合并图 PNG；告警路径用时间窗数据点现渲 PNG。
	// 统一 image/png cid 内嵌——SVG 邮件客户端普遍剥离（Gmail/Outlook/163/QQ），Zabbix/Grafana 附图同为 PNG。
	// 渠道级 attach_graph 开关（告警模板页）：false=不附图（对齐操作级 GraphMode=off 的通道化版本）。
	var chartPNG []byte
	if ch.AttachGraph {
		if len(p.PrebuiltChart) > 0 {
			chartPNG = p.PrebuiltChart
		} else if len(p.Points) >= 2 {
			chartPNG = BuildAlertPNG(&p, 600, 240)
		}
	}
	var msg string
	if len(chartPNG) > 0 {
		// multipart/related 内嵌 PNG 附件（cid 引用）。
		// 不能用 data URI——163/QQ/Gmail 等邮箱的安全策略会剥离 data: 图片（Zabbix 同样采用 cid 方案）。
		htmlBody := buildAlertEmailHTML(p, body, "cid:alert-chart@go-mon")
		msg = buildMultipartRelated(from, to, subject, htmlBody, "chart.png", "image/png", chartPNG)
	} else {
		htmlBody := buildAlertEmailHTML(p, body, "")
		msg = fmt.Sprintf("From: %s\r\nTo: %s\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s",
			from, strings.Join(to, ", "), subject, htmlBody)
	}
	addr := fmt.Sprintf("%s:%d", host, port)
	auth := smtp.PlainAuth("", user, pass, host)

	// 端口 465/993/995 走隐式 TLS（先 TLS 握手再 SMTP）；
	// 25/587/2525 走明文 + STARTTLS（SMTP 会话内协商升级）。
	implicitTLS := port == 465 || port == 993 || port == 995
	if step != nil {
		if implicitTLS {
			step(fmt.Sprintf("SMTP 连接 %s（隐式 TLS 模式）", addr))
		} else {
			step(fmt.Sprintf("SMTP 连接 %s（STARTTLS 模式）", addr))
		}
	}
	return sendMail(ctx, addr, host, auth, user, from, to, []byte(msg), implicitTLS, step)
}

// buildMultipartRelated 构造 multipart/related 邮件：HTML 正文 + inline 附件（cid 引用；PNG 图表）。
func buildMultipartRelated(from string, to []string, subject, html, fileName, contentType string, chart []byte) string {
	boundary := "b_" + strconv.FormatInt(time.Now().UnixNano(), 36)
	var sb strings.Builder
	sb.WriteString("From: " + from + "\r\nTo: " + strings.Join(to, ", ") + "\r\nSubject: " + subject + "\r\nMIME-Version: 1.0\r\n")
	sb.WriteString("Content-Type: multipart/related; type=\"text/html\"; boundary=\"" + boundary + "\"\r\n\r\n")
	sb.WriteString("--" + boundary + "\r\nContent-Type: text/html; charset=UTF-8\r\nContent-Transfer-Encoding: 8bit\r\n\r\n")
	sb.WriteString(html + "\r\n")
	sb.WriteString("--" + boundary + "\r\nContent-Type: " + contentType + "; name=\"" + fileName + "\"\r\nContent-Transfer-Encoding: base64\r\n")
	sb.WriteString("Content-ID: <alert-chart@go-mon>\r\nContent-Disposition: inline; filename=\"" + fileName + "\"\r\n\r\n")
	sb.WriteString(base64.StdEncoding.EncodeToString(chart) + "\r\n")
	sb.WriteString("--" + boundary + "--\r\n")
	return sb.String()
}

// buildAlertEmailHTML 组装 HTML 邮件正文：消息文本 + 统计表格（富文本）+ 图表。
func buildAlertEmailHTML(p domain.AlertPayload, textBody, chartSrc string) string {
	var b strings.Builder
	b.WriteString(`<!DOCTYPE html><html><body style="font-family:Menlo,Consolas,monospace;font-size:13px;color:#333;max-width:780px">`)
	b.WriteString(`<pre style="white-space:pre-wrap;background:#f6f8fa;padding:12px;border-radius:6px;border:1px solid #e5e7eb">`)
	b.WriteString(escapeXML(textBody))
	b.WriteString(`</pre>`)
	// 统计表格（报表路径）：实例 | 指标 | 当前 | 平均 | 最大 | 最小。
	if len(p.SummaryRows) > 0 {
		b.WriteString(`<table style="width:100%;border-collapse:collapse;font-size:12px;margin-top:10px">`)
		b.WriteString(`<tr>`)
		for _, h := range []string{"实例", "指标", "当前", "平均", "最大", "最小"} {
			b.WriteString(`<th style="background:#f0f4f8;border:1px solid #e5e7eb;padding:5px 8px;text-align:left">` + h + `</th>`)
		}
		b.WriteString(`</tr>`)
		for ri, row := range p.SummaryRows {
			bg := ""
			if ri%2 == 1 {
				bg = `background:#fafbfc;`
			}
			b.WriteString(`<tr>`)
			for ci, cell := range row {
				align := ""
				if ci >= 2 {
					align = `text-align:right;`
				}
				style := bg + `border:1px solid #e5e7eb;padding:4px 8px;` + align
				if ci >= 2 {
					style += `font-weight:600;color:#3b82f6;`
				}
				b.WriteString(`<td style="` + style + `">` + escapeXML(cell) + `</td>`)
			}
			b.WriteString(`</tr>`)
		}
		b.WriteString(`</table>`)
	}
	// 附带告警时序图（chartSrc 非空时：cid 引用 multipart 附件）。
	// 外层调用已保证：PrebuiltChart 路径必然有图；告警路径 Points>=2 才传 cid。
	if chartSrc != "" {
		b.WriteString(fmt.Sprintf(`<img src="%s" alt="alert graph" style="max-width:100%%;border:1px solid #e5e7eb;border-radius:6px;margin-top:10px"/>`,
			escapeXML(chartSrc)))
	}
	if p.GraphURL != "" {
		b.WriteString(fmt.Sprintf(`<p><a href="%s" style="color:#3b82f6">在线查看图表 →</a></p>`, escapeXML(p.GraphURL)))
	}
	// 正文只含统计值文字（MessageBody 由发送方组装），不附完整数据点表。
	b.WriteString(`</body></html>`)
	return b.String()
}

func convertPoints(pts []domain.AlertPoint) []Point {
	out := make([]Point, 0, len(pts))
	for _, pt := range pts {
		out = append(out, Point{TS: pt.TS, V: pt.V})
	}
	return out
}

// smtpSessionTimeout 是 SMTP 会话总时长上限（连接建立后到 QUIT 完成为止）。
// 邮件服务器偶发挂起（灰名单延迟、网络半开）时保证发信 goroutine 必然返回。
const smtpSessionTimeout = 60 * time.Second

// sendMail 统一 SMTP 发信（隐式 TLS 与 STARTTLS 两种模式），替代原 sendMailSSL 与 smtp.SendMail：
//   - 拨号 10s 超时且受 ctx 取消；
//   - 整个会话（TLS 握手、认证、信封、DATA、QUIT）受 conn.SetDeadline 总时长保护；
//   - 引擎 ctx 到期立即缩短 deadline，会话随即失败返回（不遗留挂起 goroutine）。
// step 回调记录各步骤日志（渠道测试回显）。
func sendMail(ctx context.Context, addr, host string, auth smtp.Auth, user, from string, to []string, msg []byte, implicitTLS bool, step func(string)) error {
	log := func(s string) {
		if step != nil {
			step(s)
		}
	}
	log(fmt.Sprintf("TCP 连接 %s", addr))
	dialer := &net.Dialer{Timeout: 10 * time.Second}
	conn, err := dialer.DialContext(ctx, "tcp", addr)
	if err != nil {
		return fmt.Errorf("dial %s: %w", addr, err)
	}
	defer conn.Close()
	// 会话总 deadline + ctx 取消联动（ctx 到期立即缩 deadline 触发 IO 失败）。
	deadline := time.Now().Add(smtpSessionTimeout)
	_ = conn.SetDeadline(deadline)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()

	var c *smtp.Client
	if implicitTLS {
		// 隐式 TLS：在裸 TCP 连接上立即 TLS 握手。
		tlsConn := tls.Client(conn, &tls.Config{ServerName: host})
		log(fmt.Sprintf("TLS 握手 %s", host))
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			return fmt.Errorf("tls handshake %s: %w", host, err)
		}
		c, err = smtp.NewClient(tlsConn, host)
	} else {
		c, err = smtp.NewClient(conn, host)
	}
	if err != nil {
		return fmt.Errorf("smtp client: %w", err)
	}
	defer c.Close()
	// STARTTLS 模式：服务器支持时升级加密（不支持则明文，与原 smtp.SendMail 行为一致）。
	if !implicitTLS {
		if ok, _ := c.Extension("STARTTLS"); ok {
			log(fmt.Sprintf("STARTTLS 升级 %s", host))
			if err := c.StartTLS(&tls.Config{ServerName: host}); err != nil {
				return fmt.Errorf("smtp starttls: %w", err)
			}
		}
	}
	log("SMTP 会话建立")
	if auth != nil && user != "" {
		log(fmt.Sprintf("SMTP 认证（用户 %s）", user))
		if err := c.Auth(auth); err != nil {
			return fmt.Errorf("smtp auth: %w", err)
		}
		log("认证成功")
	}
	log(fmt.Sprintf("MAIL FROM %s", from))
	if err := c.Mail(from); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range to {
		log(fmt.Sprintf("RCPT TO %s", rcpt))
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt %s: %w", rcpt, err)
		}
	}
	log("发送正文（DATA）")
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp data close: %w", err)
	}
	if err := c.Quit(); err != nil {
		return fmt.Errorf("smtp quit: %w", err)
	}
	log("发送完成（QUIT ok）")
	return nil
}

// httpPostJSON 公用：POST JSON，5s 超时。step 记录请求与响应状态。
func httpPostJSON(ctx context.Context, url string, body []byte, step func(string)) error {
	log := func(s string) {
		if step != nil {
			step(s)
		}
	}
	log(fmt.Sprintf("POST %s", url))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("alerting: http post: %w", err)
	}
	defer resp.Body.Close()
	log(fmt.Sprintf("响应 HTTP %d", resp.StatusCode))
	if resp.StatusCode >= 300 {
		// 读响应体前 200 字节辅助排障（钉钉/飞书错误信息在 body 里）
		buf := make([]byte, 200)
		n, _ := resp.Body.Read(buf)
		if n > 0 {
			log(fmt.Sprintf("响应体：%s", string(buf[:n])))
		}
		return fmt.Errorf("alerting: channel returned %d", resp.StatusCode)
	}
	return nil
}
