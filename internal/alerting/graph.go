// Package alerting 的告警图表生成：用 SVG 自绘时序图（零第三方依赖）。
// 告警触发时把触发指标前后时间窗的数据画成折线图，邮件渠道内嵌 PNG/附件，
// IM 渠道附图表链接。对标 Zabbix 告警邮件中的 Problem 图表。
package alerting

import (
	"fmt"
	"strings"
	"time"

	"go-mon/internal/domain"
)

// Point 是画图用的一个数据点（unix 秒 + 值）。
type Point struct {
	TS int64
	V  float64
}

// BuildAlertSVG 把一条 series 的数据画成 SVG 折线图。
// 简洁形态对标 Zabbix problem graph：标题 + 时间轴刻度 + 值轴 + 面积折线 + 阈值线。
func BuildAlertSVG(p domain.AlertPayload, points []Point, width, height int) string {
	if width <= 0 {
		width = 600
	}
	if height <= 0 {
		height = 220
	}
	const (
		padL = 56 // 左侧值轴标签
		padR = 12
		padT = 30 // 标题
		padB = 22 // 时间轴
	)
	plotW := width - padL - padR
	plotH := height - padT - padB

	// 全量数据点参与绘图：全零序列也画零值平线（过滤会误判成"数据不足"），
	// 上游 QueryBatch/attach 已按 Valid 丢弃无效点。
	valid := make([]Point, 0, len(points))
	var minV, maxV float64 = 1e18, -1e18
	var minT, maxT int64 = 1e18, 0
	for _, pt := range points {
		valid = append(valid, pt)
		if pt.V < minV {
			minV = pt.V
		}
		if pt.V > maxV {
			maxV = pt.V
		}
		if pt.TS <= minT {
			minT = pt.TS
		}
		if pt.TS > maxT {
			maxT = pt.TS
		}
	}
	if maxT == 0 || maxT <= minT {
		if minT > maxT { // 空数据：时间轴复位（旧实现会带出 1e18 哨兵导致异常年份刻度）
			minT, maxT = 0, 3600
		} else {
			maxT = minT + 3600
		}
	}
	if minV > maxV { // 空数据：值轴复位为 0..1（旧实现会带出 1e18 哨兵产生异常刻度）
		minV, maxV = 0, 1
	}
	if maxV <= minV {
		maxV = minV + 1
	}
	// 值轴上留 8% 余量
	maxV += (maxV - minV) * 0.08

	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="Menlo,Consolas,monospace" font-size="10">`, width, height, width, height))
	b.WriteString(`<rect width="100%" height="100%" fill="#ffffff"/>`)

	// 标题（设备名：端口：告警项，对齐 Zabbix 问题图的阅读顺序）
	title := alertGraphTitle(&p)
	b.WriteString(fmt.Sprintf(`<text x="%d" y="16" fill="#333" font-size="12" font-weight="bold">%s</text>`, padL, escapeXML(truncate(title, 60))))

	// 网格与值轴刻度（4 条水平线）
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4
		y := padT + float64(plotH) - frac*float64(plotH)
		v := minV + frac*(maxV-minV)
		b.WriteString(fmt.Sprintf(`<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" stroke="#e5e7eb" stroke-width="1"/>`, padL, y, width-padR, y))
		b.WriteString(fmt.Sprintf(`<text x="%d" y="%.1f" fill="#666" text-anchor="end">%s</text>`, padL-6, y+3, compactNum(v)))
	}

	// 时间轴刻度（4 个）
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4
		x := padL + frac*float64(plotW)
		ts := minT + int64(frac*float64(maxT-minT))
		b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%d" x2="%.1f" y2="%d" stroke="#e5e7eb" stroke-width="1"/>`, x, padT, x, padT+plotH))
		b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%d" fill="#666" text-anchor="middle">%s</text>`, x, height-8, time.Unix(ts, 0).Format("15:04")))
	}

	// 面积 + 折线（蓝色主色，对齐前端 uPlot 配色）
	if len(valid) >= 2 {
		px := func(ts int64) float64 { return padL + float64(ts-minT)/float64(maxT-minT)*float64(plotW) }
		py := func(v float64) float64 { return padT + float64(plotH) - (v-minV)/(maxV-minV)*float64(plotH) }
		line := make([]string, 0, len(valid))
		for _, pt := range valid {
			line = append(line, fmt.Sprintf("%.1f,%.1f", px(pt.TS), py(pt.V)))
		}
		area := fmt.Sprintf("M%s L%.1f,%.1f L%.1f,%.1f Z",
			strings.Join(line, " L"), px(valid[len(valid)-1].TS), float64(padT+plotH), px(valid[0].TS), float64(padT+plotH))
		b.WriteString(fmt.Sprintf(`<path d="%s" fill="#3b82f6" fill-opacity="0.15"/>`, area))
		b.WriteString(fmt.Sprintf(`<polyline points="%s" fill="none" stroke="#3b82f6" stroke-width="2" stroke-linejoin="round"/>`, strings.Join(line, " ")))

		// 阈值线（红色虚线）
		if p.Threshold > minV && p.Threshold < maxV {
			ty := py(p.Threshold)
			b.WriteString(fmt.Sprintf(`<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" stroke="#f87171" stroke-width="1.5" stroke-dasharray="5,4"/>`, padL, ty, width-padR, ty))
			b.WriteString(fmt.Sprintf(`<text x="%d" y="%.1f" fill="#f87171" text-anchor="end">阈值 %s</text>`, width-padR, ty-4, compactNum(p.Threshold)))
		}

		// 最新值点标记
		last := valid[len(valid)-1]
		b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="3.5" fill="#3b82f6" stroke="#fff" stroke-width="1.5"/>`, px(last.TS), py(last.V)))
	} else {
		b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" fill="#999" text-anchor="middle">数据不足</text>`, padL+plotW/2, padT+plotH/2))
	}

	b.WriteString(`</svg>`)
	return b.String()
}

// pathBody 生成 M 之后的路径体：smooth 时 Catmull-Rom→三次贝塞尔（对齐设备面板 uPlot spline），否则直线段。
func pathBody(coords [][2]float64, smooth bool) string {
	if len(coords) < 3 {
		smooth = false
	}
	var sb strings.Builder
	if !smooth {
		for i := 1; i < len(coords); i++ {
			sb.WriteString(fmt.Sprintf("L%.1f,%.1f ", coords[i][0], coords[i][1]))
		}
		return sb.String()
	}
	for i := 0; i < len(coords)-1; i++ {
		p0 := coords[max2(i-1, 0)]
		p1 := coords[i]
		p2 := coords[i+1]
		p3 := coords[min2(i+2, len(coords)-1)]
		c1x := p1[0] + (p2[0]-p0[0])/6
		c1y := p1[1] + (p2[1]-p0[1])/6
		c2x := p2[0] - (p3[0]-p1[0])/6
		c2y := p2[1] - (p3[1]-p1[1])/6
		sb.WriteString(fmt.Sprintf("C%.1f,%.1f %.1f,%.1f %.1f,%.1f ", c1x, c1y, c2x, c2y, p2[0], p2[1]))
	}
	return sb.String()
}

func max2(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func min2(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// PanelLine 是面板中的一条线（同实例多指标，如上下行各一条）。
type PanelLine struct {
	Key    string // series_key（统计行标签回查模板元数据用）
	Label  string
	Color  string // 空=按面板颜色池轮转
	Smooth bool   // 平滑曲线（对齐模板卡配置）
	Points []Point
}

// MultiPanel 合并图的每个子面板（标题 + 一或多条线）。
// Lines 非空时按多条线绘制（图例标注）；否则回退单线 Points（兼容）。
type MultiPanel struct {
	Title  string
	Unit   string // 值单位（bps/%），面板当前值与值轴标注
	Points []Point
	Lines  []PanelLine
}

// BuildMultiSVG 把多个序列画进一张 SVG：垂直堆叠，每序列一个面板，
// 共享时间范围（对齐比对），各面板独立值轴。用于报表推送的合并图形。
func BuildMultiSVG(panels []MultiPanel, width, panelH int) string {
	if width <= 0 {
		width = 760
	}
	if panelH <= 0 {
		panelH = 240
	}
	// 过滤有效面板（Points 单线或 Lines 多线任一有数据）
	valid := make([]MultiPanel, 0, len(panels))
	for _, pn := range panels {
		if len(pn.Points) > 0 || len(pn.Lines) > 0 {
			valid = append(valid, pn)
		}
	}
	if len(valid) == 0 {
		return ""
	}
	// 共享时间范围（Lines 多线时遍历各线的点）
	var minT, maxT int64 = 1e18, 0
	for _, pn := range valid {
		allPts := pn.Points
		for _, ln := range pn.Lines {
			allPts = append(allPts, ln.Points...)
		}
		for _, pt := range allPts {
			if pt.TS < minT {
				minT = pt.TS
			}
			if pt.TS > maxT {
				maxT = pt.TS
			}
		}
	}
	if maxT <= minT {
		maxT = minT + 3600
	}

	const (
		padL = 56
		padR = 12
		padH = 55 // 面板头部（标题行 16 + 图例色块/线名 33 + 统计行 47）
		padB = 20 // 时间轴（仅最底面板）
	)
	height := padB + len(valid)*panelH
	var b strings.Builder
	b.WriteString(fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" font-family="Menlo,Consolas,monospace" font-size="10">`, width, height, width, height))
	b.WriteString(`<rect width="100%" height="100%" fill="#ffffff"/>`)

	// 面积渐变（每色一个，对齐设备面板 uPlot 渐变填充）
	b.WriteString(`<defs>`)
	for i, c := range panelColors {
		b.WriteString(fmt.Sprintf(`<linearGradient id="grad%d" x1="0" y1="0" x2="0" y2="1">`, i))
		b.WriteString(fmt.Sprintf(`<stop offset="0%%" stop-color="%s" stop-opacity="0.28"/>`, c))
		b.WriteString(fmt.Sprintf(`<stop offset="100%%" stop-color="%s" stop-opacity="0.02"/>`, c))
		b.WriteString(`</linearGradient>`)
	}
	b.WriteString(`</defs>`)

	px := func(ts int64) float64 { return padL + float64(ts-minT)/float64(maxT-minT)*float64(width-padL-padR) }

	for i, pn := range valid {
		top := padB + i*panelH // 面板顶（含标题/图例区）
		plotT := top + padH
		plotH := panelH - padH - padB // 每面板底部预留 padB 时间轴带（各面板独立时间轴）
		// 面板 min/max（Lines 多线时汇总各线）
		var minV, maxV float64 = 1e18, -1e18
		allPanelPts := pn.Points
		for _, ln := range pn.Lines {
			allPanelPts = append(allPanelPts, ln.Points...)
		}
		for _, pt := range allPanelPts {
			if pt.V < minV {
				minV = pt.V
			}
			if pt.V > maxV {
				maxV = pt.V
			}
		}
		if maxV <= minV {
			maxV = minV + 1
		}
		maxV += (maxV - minV) * 0.08
		py := func(v float64) float64 { return float64(plotT) + float64(plotH) - (v-minV)/(maxV-minV)*float64(plotH) }

		// 标题（最新值在多线图例中展示；单线兼容时仍显示）
		b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" fill="#333" font-size="12" font-weight="bold">%s</text>`,
			padL, top+14, escapeXML(pn.Title)))
		if len(pn.Lines) == 0 && len(pn.Points) > 0 {
			last := pn.Points[len(pn.Points)-1]
			b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" fill="#3b82f6" font-size="11" text-anchor="end">%s</text>`,
				width-padR, top+14, CompactUnit(last.V, pn.Unit)))
		}

		// 网格 + 值轴
		for j := 0; j <= 4; j++ {
			frac := float64(j) / 4
			y := float64(plotT) + float64(plotH) - frac*float64(plotH)
			v := minV + frac*(maxV-minV)
			b.WriteString(fmt.Sprintf(`<line x1="%d" y1="%.1f" x2="%d" y2="%.1f" stroke="#e5e7eb" stroke-width="1"/>`, padL, y, width-padR, y))
			b.WriteString(fmt.Sprintf(`<text x="%d" y="%.1f" fill="#666" text-anchor="end">%s</text>`, padL-6, y+3, compactNum(v)))
		}
		// 时间刻度（每面板独立时间轴，标签位于本面板底部轴带内）
		for j := 0; j <= 4; j++ {
			frac := float64(j) / 4
			x := padL + frac*float64(width-padL-padR)
			b.WriteString(fmt.Sprintf(`<line x1="%.1f" y1="%d" x2="%.1f" y2="%d" stroke="#e5e7eb" stroke-width="1"/>`, x, plotT, x, plotT+plotH))
			ts := minT + int64(frac*float64(maxT-minT))
			b.WriteString(fmt.Sprintf(`<text x="%.1f" y="%d" fill="#666" text-anchor="middle">%s</text>`, x, plotT+plotH+13, time.Unix(ts, 0).Format("15:04")))
		}
		// 绘制：Lines 多线（每线折线+图例）或 Points 单线（兼容）
		lines := pn.Lines
		if len(lines) == 0 && len(pn.Points) > 0 {
			lines = []PanelLine{{Label: "", Points: pn.Points}}
		}
		if len(lines) == 0 || len(lines[0].Points) < 2 {
			b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" fill="#999" text-anchor="middle">数据不足</text>`, padL+(width-padL-padR)/2, plotT+plotH/2))
		} else {
			for li, ln := range lines {
				color := ln.Color
				ci := 0
				if color == "" {
					ci = li % len(panelColors)
					color = panelColors[ci]
				} else {
					for j, pc := range panelColors {
						if pc == color {
							ci = j
							break
						}
					}
				}
				pts := ln.Points
				coords := make([][2]float64, 0, len(pts))
				for _, pt := range pts {
					coords = append(coords, [2]float64{px(pt.TS), py(pt.V)})
				}
				// 面积填充（每线渐变，对齐设备面板）
				area := fmt.Sprintf("M%.1f,%.1f ", coords[0][0], coords[0][1])
				area += pathBody(coords, ln.Smooth)
				area += fmt.Sprintf(" L%.1f,%.1f L%.1f,%.1f Z", coords[len(coords)-1][0], float64(plotT)+float64(plotH), coords[0][0], float64(plotT)+float64(plotH))
				b.WriteString(fmt.Sprintf(`<path d="%s" fill="url(#grad%d)"/>`, area, ci))
				// 主线：平滑配置走 Catmull-Rom 贝塞尔，否则折线
				main := fmt.Sprintf("M%.1f,%.1f ", coords[0][0], coords[0][1])
				main += pathBody(coords, ln.Smooth)
				b.WriteString(fmt.Sprintf(`<path d="%s" fill="none" stroke="%s" stroke-width="2" stroke-linejoin="round"/>`, main, color))
				lastPt := pts[len(pts)-1]
				b.WriteString(fmt.Sprintf(`<circle cx="%.1f" cy="%.1f" r="3" fill="%s" stroke="#fff" stroke-width="1.5"/>`, px(lastPt.TS), py(lastPt.V), color))
			}
			// 图例统计行（对齐设备面板 stats）：色块 + 线名 + 当前/均/峰，按面板宽均分防重叠
			if len(lines) > 0 {
				plotW := width - padL - padR
				cellW := plotW / len(lines)
				for li, ln := range lines {
					color := ln.Color
					if color == "" {
						color = panelColors[li%len(panelColors)]
					}
					cur, avg, mx := "-", "-", "-"
					if n := len(ln.Points); n > 0 {
						var sum, mv float64 = 0, -1e18
						for _, pt := range ln.Points {
							sum += pt.V
							if pt.V > mv {
								mv = pt.V
							}
						}
						cur = CompactUnit(ln.Points[n-1].V, pn.Unit)
						avg = CompactUnit(sum/float64(n), pn.Unit)
						mx = CompactUnit(mv, pn.Unit)
					}
					lx := padL + li*cellW
					b.WriteString(fmt.Sprintf(`<rect x="%d" y="%d" width="8" height="8" fill="%s" rx="1.5"/>`, lx, top+25, color))
					b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" fill="#555" font-size="11">%s</text>`,
						lx+12, top+33, escapeXML(truncate(ln.Label, 16))))
					b.WriteString(fmt.Sprintf(`<text x="%d" y="%d" fill="#888" font-size="10">%s / 均 %s / 峰 %s</text>`,
						lx+12, top+47, escapeXML(cur), escapeXML(avg), escapeXML(mx)))
				}
			}
		}
	}
	b.WriteString(`</svg>`)
	return b.String()
}

// panelColors 面板多线配色池（与前端 uPlot 配色一致）。
var panelColors = []string{"#3b82f6", "#10b981", "#f59e0b", "#8b5cf6", "#ef4444", "#06b6d4"}

func escapeXML(s string) string {
	s = strings.ReplaceAll(s, "&", "&amp;")
	s = strings.ReplaceAll(s, "<", "&lt;")
	s = strings.ReplaceAll(s, ">", "&gt;")
	s = strings.ReplaceAll(s, `"`, "&quot;")
	return s
}

// alertGraphTitle 告警图标题：设备名：端口（实例）：告警项。
// 对齐 Zabbix 问题图的阅读顺序（主机 → 监控项 → 触发器），端口为实例展示名
// （如 GigabitEthernet0/0.600）；缺失段自动跳过。
func alertGraphTitle(p *domain.AlertPayload) string {
	parts := make([]string, 0, 3)
	if p != nil && p.DeviceName != "" {
		parts = append(parts, p.DeviceName)
	}
	if p != nil && p.Instance != "" {
		parts = append(parts, p.Instance)
	}
	if p != nil && p.RuleName != "" {
		parts = append(parts, p.RuleName)
	}
	if len(parts) == 0 {
		return "告警图表"
	}
	return strings.Join(parts, "：")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// compactUnit 带单位缩写值（面板当前值标注）。
func CompactUnit(v float64, unit string) string {
	s := compactNum(v)
	if unit != "" && unit != "%" {
		s += unit
	}
	return s
}

func compactNum(v float64) string {
	abs := v
	if abs < 0 {
		abs = -abs
	}
	switch {
	case abs >= 1e9:
		return fmt.Sprintf("%.1fG", v/1e9)
	case abs >= 1e6:
		return fmt.Sprintf("%.1fM", v/1e6)
	case abs >= 1e3:
		return fmt.Sprintf("%.1fK", v/1e3)
	default:
		return fmt.Sprintf("%.1f", v)
	}
}
