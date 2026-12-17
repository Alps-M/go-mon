// Package alerting 的宏引擎：Zabbix 风格告警消息宏展开。
// 动作/渠道可自定义消息模板（标题+正文），未配置时用内置默认模板。
// 宏集对标 Zabbix trigger/event 宏的常用子集：
//
//	{{TRIGGER.NAME}}      规则（触发器）名
//	{{EVENT.SEVERITY}}    严重级别
//	{{EVENT.STATUS}}      PROBLEM / RESOLVED
//	{{EVENT.AGE}}         事件持续时长（恢复时=告警总时长）
//	{{EVENT.DATE}}        事件时间（日期）
//	{{EVENT.TIME}}        事件时间（时分秒）
//	{{HOST.NAME}}         设备名
//	{{HOST.IP}}           设备地址
//	{{ITEM.NAME}}         可读指标名（组/指标 [实例标签]，与问题页 metric_label 同格式）
//	{{ITEM.KEY}}          series key
//	{{ITEM.VALUE}}        触发时当前值
//	{{ITEM.LASTVALUE}}    最新值（同 VALUE）
//	{{TRIGGER.THRESHOLD}} 阈值
//	{{TRIGGER.OPERATOR}}  操作符
//	{{EVENT.GRAPHURL}}    告警图表链接（指向设备详情页图表时间段）
package alerting

import (
	"fmt"
	"strconv"
	"strings"

	"go-mon/internal/domain"
)

// macroValues 从载荷提取宏表。
func macroValues(p domain.AlertPayload) map[string]string {
	status := "PROBLEM"
	if p.State == domain.AlertStateResolved {
		status = "RESOLVED"
	}
	sev := strings.ToUpper(p.Severity)
	sevNum := map[string]int{
		domain.AlertSeverityInfo: 1, domain.AlertSeverityWarning: 2, domain.AlertSeverityAverage: 3,
		domain.AlertSeverityHigh: 4, domain.AlertSeverityCritical: 5,
	}[p.Severity]
	if sevNum == 0 {
		sevNum = 1
	}
	host := p.DeviceName
	if p.DeviceHost != "" && p.DeviceHost != host {
		host = fmt.Sprintf("%s (%s)", p.DeviceName, p.DeviceHost)
	}
	m := map[string]string{
		"TRIGGER.NAME":      p.RuleName,
		"EVENT.SEVERITY":    sev,
		"EVENT.NSEVERITY":   strconv.Itoa(sevNum),
		"EVENT.DURATION":    p.Duration,
		"EVENT.STATUS":      status,
		"EVENT.AGE":         p.Duration,
		"EVENT.DATE":        p.Timestamp.Format("2006-01-02"),
		"EVENT.TIME":        p.Timestamp.Format("15:04:05"),
		"HOST.NAME":         host,
		"HOST.IP":           p.DeviceHost,
		"HOST.ID":           strconv.FormatInt(p.DeviceID, 10),
		"ITEM.NAME":         p.Instance,
		"ITEM.KEY":          p.SeriesKey,
		"ITEM.VALUE":        "-",
		"ITEM.LASTVALUE":    "-",
		"TRIGGER.THRESHOLD": valueWithUnitStr(p.Threshold, p.SeriesUnit),
		"TRIGGER.OPERATOR":  p.Operator,
		"EVENT.GRAPHURL":    p.GraphURL,
		"EVENT.GRAPHURL.1H": p.GraphURL,
		// 自动发现事件宏（Scene=discovery 时填充）
		"DISCOVERY.TARGET":  p.DiscoveryTarget,
		"DISCOVERY.AGENT":   p.DiscoveryAgent,
		"DISCOVERY.DEVICES": p.DiscoveryDevices,
	}
	if p.Value != nil {
		m["ITEM.VALUE"] = valueWithUnitStr(*p.Value, p.SeriesUnit)
		m["ITEM.LASTVALUE"] = valueWithUnitStr(*p.Value, p.SeriesUnit)
	}
	return m
}

// valueWithUnitStr 带单位格式化数值（跟随模板 series 的 unit，如 bps/%）。
// bps 按 K/M/G 压缩，% 直接附加，其他单位原值+单位后缀。
func valueWithUnitStr(v float64, unit string) string {
	if unit == "" {
		return formatNum(v)
	}
	return CompactUnit(v, unit)
}

// ExpandMacros 展开 Zabbix 风格宏：{{NAME}} → 值；未定义的宏保留原文（便于发现拼写错误）。
// 双层花括号（{{X}}）与 Zabbix 文档习惯一致，避免与模板引擎的单层花括号冲突。
func ExpandMacros(tpl string, p domain.AlertPayload) string {
	if tpl == "" || !strings.Contains(tpl, "{{") {
		return tpl
	}
	m := macroValues(p)
	var b strings.Builder
	for i := 0; i < len(tpl); {
		if tpl[i] == '{' && i+1 < len(tpl) && tpl[i+1] == '{' {
			if end := strings.Index(tpl[i:], "}}"); end > 2 {
				name := strings.TrimSpace(tpl[i+2 : i+end])
				if v, ok := m[name]; ok {
					b.WriteString(v)
					i += end + 2
					continue
				}
			}
		}
		b.WriteByte(tpl[i])
		i++
	}
	return b.String()
}

// DefaultMessageTitle 默认消息标题模板（Zabbix 默认 action message 风格）。
const DefaultMessageTitle = `{{EVENT.STATUS}}: {{TRIGGER.NAME}} - {{ITEM.NAME}}`

// DefaultMessageBody 默认消息正文模板。
const DefaultMessageBody = `严重级别: {{EVENT.SEVERITY}}
{{EVENT.STATUS}}: {{TRIGGER.NAME}}
设备: {{HOST.NAME}}
实例: {{ITEM.NAME}}
当前值: {{ITEM.VALUE}} (阈值 {{TRIGGER.OPERATOR}} {{TRIGGER.THRESHOLD}})
持续: {{EVENT.AGE}}
时间: {{EVENT.DATE}} {{EVENT.TIME}}
图表: {{EVENT.GRAPHURL}}`

// RenderMessage 渲染标题与正文：模板为空时用默认模板。
// 兼容旧调用：无场景时用全局默认模板。
func RenderMessage(titleTpl, bodyTpl string, p domain.AlertPayload) (title, body string) {
	// 场景默认模板：自定义为空时按场景回退
	if p.Scene != "" {
		if def, ok := defaultSceneTemplates[p.Scene]; ok {
			if strings.TrimSpace(titleTpl) == "" {
				titleTpl = def[0]
			}
			if strings.TrimSpace(bodyTpl) == "" {
				bodyTpl = def[1]
			}
		}
	}
	if strings.TrimSpace(titleTpl) == "" {
		titleTpl = DefaultMessageTitle
	}
	if strings.TrimSpace(bodyTpl) == "" {
		bodyTpl = DefaultMessageBody
	}
	return ExpandMacros(titleTpl, p), ExpandMacros(bodyTpl, p)
}

// 场景默认模板（参考 Zabbix 默认 media message，按 operation 类型区分）。
var defaultSceneTemplates = map[string][2]string{
	domain.AlertSceneProblem: {
		`🔥 {{TRIGGER.NAME}}: {{ITEM.NAME}} 异常`,
		`严重级别: {{EVENT.SEVERITY}}
{{EVENT.STATUS}}: {{TRIGGER.NAME}}
设备: {{HOST.NAME}}
实例: {{ITEM.NAME}}
当前值: {{ITEM.VALUE}} (阈值 {{TRIGGER.OPERATOR}} {{TRIGGER.THRESHOLD}})
时间: {{EVENT.DATE}} {{EVENT.TIME}}
图表: {{EVENT.GRAPHURL}}`,
	},
	domain.AlertSceneRecovery: {
		`✅ {{TRIGGER.NAME}}: {{ITEM.NAME}} 已恢复`,
		`严重级别: {{EVENT.SEVERITY}}
{{EVENT.STATUS}}: {{TRIGGER.NAME}}
设备: {{HOST.NAME}}
实例: {{ITEM.NAME}}
告警持续: {{EVENT.AGE}}
恢复时间: {{EVENT.DATE}} {{EVENT.TIME}}
图表: {{EVENT.GRAPHURL}}`,
	},
	domain.AlertSceneUpdate: {
		`⚠️ {{TRIGGER.NAME}} 持续告警 ({{EVENT.AGE}})`,
		`严重级别: {{EVENT.SEVERITY}}
{{EVENT.STATUS}}: {{TRIGGER.NAME}}
设备: {{HOST.NAME}}
实例: {{ITEM.NAME}}
当前值: {{ITEM.VALUE}} (阈值 {{TRIGGER.OPERATOR}} {{TRIGGER.THRESHOLD}})
已持续: {{EVENT.AGE}}
更新时间: {{EVENT.DATE}} {{EVENT.TIME}}
图表: {{EVENT.GRAPHURL}}`,
	},
	domain.AlertSceneDiscovery: {
		`🔍 {{TRIGGER.NAME}}`,
		`{{TRIGGER.NAME}}
发现目标: {{DISCOVERY.TARGET}}
执行 Agent: {{DISCOVERY.AGENT}}
详情: {{DISCOVERY.DEVICES}}
时间: {{EVENT.DATE}} {{EVENT.TIME}}`,
	},
}

// RenderActionMessage 按动作的场景模板渲染：根据 payload.Scene 选对应模板。
// 模板为空时回退该场景的默认模板；兼容旧 MsgTitle/MsgBody 字段。
func RenderActionMessage(a domain.AlertAction, p domain.AlertPayload) (title, body string) {
	var tt, bt string
	switch p.Scene {
	case domain.AlertSceneRecovery:
		tt, bt = a.MsgRecoveryTitle, a.MsgRecoveryBody
	case domain.AlertSceneUpdate:
		tt, bt = a.MsgUpdateTitle, a.MsgUpdateBody
	default:
		tt, bt = a.MsgProblemTitle, a.MsgProblemBody
		// 兼容旧 MsgTitle/MsgBody（存量动作无场景模板时用旧字段）
		if tt == "" && bt == "" {
			tt, bt = a.MsgTitle, a.MsgBody
		}
	}
	return RenderMessage(tt, bt, p)
}

// GraphURLFor 构造告警图表链接（指向设备详情页，带时间窗参数由前端锚点解析）。
// now 时刻前后各 30 分钟窗口。
func GraphURLFor(baseURL string, deviceID int64) string {
	if baseURL == "" {
		return ""
	}
	return fmt.Sprintf("%s/devices/%d", strings.TrimRight(baseURL, "/"), deviceID)
}

// RenderChannelFallback 渠道级场景模板回退渲染：动作模板优先，其次渠道模板，最后内置默认。
// 对齐 Zabbix 语义：Media Type 预置默认消息模板，Action 可覆盖。
func RenderChannelFallback(a domain.AlertAction, ch domain.AlertChannel, p domain.AlertPayload) (title, body string) {
	var tt, bt string
	// 1) 动作级场景模板
	switch p.Scene {
	case domain.AlertSceneRecovery:
		tt, bt = a.MsgRecoveryTitle, a.MsgRecoveryBody
	case domain.AlertSceneUpdate:
		tt, bt = a.MsgUpdateTitle, a.MsgUpdateBody
	default:
		tt, bt = a.MsgProblemTitle, a.MsgProblemBody
		if tt == "" && bt == "" {
			tt, bt = a.MsgTitle, a.MsgBody // 兼容旧字段
		}
	}
	// 2) 渠道级场景模板（动作未配置时回退）
	if tt == "" && bt == "" {
		switch p.Scene {
		case domain.AlertSceneRecovery:
			tt, bt = ch.MsgRecoveryTitle, ch.MsgRecoveryBody
		case domain.AlertSceneUpdate:
			tt, bt = ch.MsgUpdateTitle, ch.MsgUpdateBody
		default:
			tt, bt = ch.MsgProblemTitle, ch.MsgProblemBody
		}
	}
	return RenderMessage(tt, bt, p)
}
