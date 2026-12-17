// Package alerting 的告警图表 PNG 渲染：纯 Go 光栅化（image/png + 超采样）。
// 邮件客户端普遍剥离或拒绝渲染 SVG 内嵌图（Gmail/Outlook/163/QQ 均不支持），
// 因此邮件附图统一输出 PNG——对齐 Zabbix/Grafana 告警邮件附图的做法。
// 文本渲染用系统 Noto Sans CJK 字体（golang.org/x/image/font/opentype），
// 找不到字体时退化为纯图形（轴刻度省略，仍可用）。
package alerting

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"go-mon/internal/domain"
)

// DefaultGraphWindow 告警附图的默认时间窗（操作步骤 GraphWindow 可覆盖）。
const DefaultGraphWindow = time.Hour

// parseGraphWindow 解析操作步骤的图表时间窗配置（"30m"/"1h"/"24h"…），非法回退 def。
func parseGraphWindow(s string, def time.Duration) time.Duration {
	if d, err := time.ParseDuration(strings.TrimSpace(s)); err == nil && d > 0 && d <= 48*time.Hour {
		return d
	}
	return def
}

// ---------------------------------------------------------------------------
// 全局字体加载（进程内一次）：优先 Noto Sans CJK（中文），退化尝试常见西文字体。
// *sfnt.Font 的方法在各自调用持独立 Buffer 时并发安全；Face 则每次渲染单独创建。
// ---------------------------------------------------------------------------

var (
	fontOnce   sync.Once
	fontReg    *sfnt.Font
	fontBold   *sfnt.Font
	fontLoaded bool
)

const fontCandidatesRegular = "/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc:/usr/share/fonts/opentype/noto/NotoSansCJK-Light.ttc:/usr/share/fonts/truetype/wqy/wqy-microhei.ttc:/usr/share/fonts/truetype/dejavu/DejaVuSans.ttf:/usr/share/fonts/truetype/lato/Lato-Medium.ttf"
const fontCandidatesBold = "/usr/share/fonts/opentype/noto/NotoSansCJK-Bold.ttc:/usr/share/fonts/opentype/noto/NotoSansCJK-Black.ttc:/usr/share/fonts/truetype/dejavu/DejaVuSans-Bold.ttf"

// pickSCFont 从字体集合中选「思源黑体 SC」样式的字形面；找不到则用第 0 张。
func pickSCFont(c *sfnt.Collection) *sfnt.Font {
	for i := 0; i < c.NumFonts(); i++ {
		f, err := c.Font(i)
		if err != nil {
			continue
		}
		if name, err := f.Name(nil, sfnt.NameIDFamily); err == nil && strings.Contains(name, "SC") {
			return f
		}
	}
	f, _ := c.Font(0)
	return f
}

// loadFontFile 解析单个字体文件（TTF/OTF/TTC 皆支持），返回字形面。
func loadFontFile(path string) *sfnt.Font {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	c, err := opentype.ParseCollection(data)
	if err != nil {
		// 单个 TTF 再试 Parse（部分旧版把单字体也按 collection 处理，通常无需）
		f, ferr := opentype.Parse(data)
		if ferr != nil {
			return nil
		}
		return f
	}
	return pickSCFont(c)
}

func initFonts() {
	for _, path := range strings.Split(fontCandidatesRegular, ":") {
		if f := loadFontFile(path); f != nil {
			fontReg = f
			break
		}
	}
	for _, path := range strings.Split(fontCandidatesBold, ":") {
		if f := loadFontFile(path); f != nil {
			fontBold = f
			break
		}
	}
	fontLoaded = fontReg != nil
}

// ---------------------------------------------------------------------------
// 渲染上下文：2x 超采样画布 + 光标原语，最后降采样得到抗锯齿 PNG。
// ---------------------------------------------------------------------------

// 调色板（与前端 uPlot 配色一致的蓝系）。
var (
	pngBG       = color.RGBA{0xff, 0xff, 0xff, 0xff}
	pngGrid     = color.RGBA{0xe5, 0xe7, 0xeb, 0xff}
	pngAxisText = color.RGBA{0x66, 0x66, 0x66, 0xff}
	pngTitle    = color.RGBA{0x33, 0x33, 0x33, 0xff}
	pngBlue     = color.RGBA{0x3b, 0x82, 0xf6, 0xff}
	pngBlueFill = color.RGBA{0x3b, 0x82, 0xf6, 0x2e} // 面积填充（约 0.18 alpha）
	pngRed      = color.RGBA{0xf8, 0x71, 0x71, 0xff}
	pngDim      = color.RGBA{0x8a, 0x8f, 0x98, 0xff}
)

type faceKey struct {
	size float64
	bold bool
}

// pen 是一次渲染的画笔：2x 画布 + per-render face 缓存。
type pen struct {
	img   *image.RGBA
	s     int
	w     int
	h     int
	faces map[faceKey]font.Face
	texts bool
}

func newPen(w, h int) *pen {
	s := 2
	p := &pen{img: image.NewRGBA(image.Rect(0, 0, w*s, h*s)), s: s, w: w, h: h, faces: map[faceKey]font.Face{}}
	for y := 0; y < p.img.Bounds().Dy(); y++ {
		fillSpan(p.img, 0, p.img.Bounds().Dx(), y, pngBG)
	}
	fontOnce.Do(initFonts)
	p.texts = fontLoaded
	return p
}

// face 取对应字号/字重的绘制面（每次渲染独立创建，并发安全）。
func (p *pen) face(size float64, bold bool) font.Face {
	k := faceKey{size, bold}
	if f, ok := p.faces[k]; ok {
		return f
	}
	src := fontReg
	if bold && fontBold != nil {
		src = fontBold
	}
	if src == nil {
		return nil
	}
	f, err := opentype.NewFace(src, &opentype.FaceOptions{Size: size * float64(p.s), DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil
	}
	p.faces[k] = f
	return f
}

// blend 一次像素 over 混合（src 预乘 alpha 混到画布）。
func (p *pen) blend(x, y int, c color.RGBA) {
	if x < 0 || y < 0 || x >= p.img.Bounds().Dx() || y >= p.img.Bounds().Dy() {
		return
	}
	if c.A == 0xff {
		off := p.img.PixOffset(x, y)
		pix := p.img.Pix[off : off+4]
		pix[0], pix[1], pix[2], pix[3] = c.R, c.G, c.B, 0xff
		return
	}
	off := p.img.PixOffset(x, y)
	pix := p.img.Pix[off : off+4]
	a := int(c.A)
	pix[0] = byte((int(c.R)*a + (0xff-a)*int(pix[0])) / 0xff)
	pix[1] = byte((int(c.G)*a + (0xff-a)*int(pix[1])) / 0xff)
	pix[2] = byte((int(c.B)*a + (0xff-a)*int(pix[2])) / 0xff)
}

// fillSpan 水平填充一段（预乘 alpha over）。
func fillSpan(img *image.RGBA, x0, x1, y int, c color.RGBA) {
	if x1 <= x0 || y < 0 || y >= img.Bounds().Dy() {
		return
	}
	if x0 < 0 {
		x0 = 0
	}
	if x1 > img.Bounds().Dx() {
		x1 = img.Bounds().Dx()
	}
	for x := x0; x < x1; x++ {
		off := img.PixOffset(x, y)
		pix := img.Pix[off : off+4]
		if c.A == 0xff {
			pix[0], pix[1], pix[2], pix[3] = c.R, c.G, c.B, 0xff
			continue
		}
		a := int(c.A)
		pix[0] = byte((int(c.R)*a + (0xff-a)*int(pix[0])) / 0xff)
		pix[1] = byte((int(c.G)*a + (0xff-a)*int(pix[1])) / 0xff)
		pix[2] = byte((int(c.B)*a + (0xff-a)*int(pix[2])) / 0xff)
		pix[3] = 0xff
	}
}

// fillCircle 实心圆（水平扫描线）。
func (p *pen) fillCircle(cx, cy, r float64, c color.RGBA) {
	R := int(math.Ceil(r * float64(p.s)))
	cxS, cyS := cx*float64(p.s), cy*float64(p.s)
	rS := r * float64(p.s)
	for dy := -R; dy <= R; dy++ {
		yy := math.Abs(float64(dy))
		if yy > rS {
			continue
		}
		half := math.Sqrt(rS*rS - yy*yy)
		fillSpan(p.img, int(math.Round(cxS-half)), int(math.Round(cxS+half)), int(math.Round(cyS))+dy, c)
	}
}

// strokePath 折线描边：沿路径以细圆点步进（宽度 lineWidth，最终像素坐标）。
func (p *pen) strokePath(coords [][2]float64, c color.RGBA, width float64) {
	r := width / 2
	const step = 0.33
	for i := 1; i < len(coords); i++ {
		x0, y0 := coords[i-1][0], coords[i-1][1]
		x1, y1 := coords[i][0], coords[i][1]
		dist := math.Hypot(x1-x0, y1-y0)
		n := int(dist/step) + 1
		for t := 0; t <= n; t++ {
			frac := float64(t) / float64(n)
			p.fillCircle(x0+(x1-x0)*frac, y0+(y1-y0)*frac, r, c)
		}
	}
}

// dashedLine 虚线（dashW/段宽 gapW，未缩放像素）。
func (p *pen) dashedLine(x0, y0, x1, y1 float64, c color.RGBA, width, dashW, gapW float64) {
	seg := dashW + gapW
	dist := math.Hypot(x1-x0, y1-y0)
	start := 0.0
	for start < dist {
		end := math.Min(start+dashW, dist)
		frac0, frac1 := start/dist, end/dist
		p.strokePath([][2]float64{{x0 + (x1-x0)*frac0, y0 + (y1-y0)*frac0}, {x0 + (x1-x0)*frac1, y0 + (y1-y0)*frac1}}, c, width)
		start += seg
	}
}

// text 绘制一行文本（anchor: 0 左 1 中 2 右；x/y 未缩放坐标；maxW<=0 不截断）。
func (p *pen) text(x, y float64, s string, col color.RGBA, size float64, bold bool, anchor int, maxW float64) {
	if !p.texts || s == "" {
		return
	}
	f := p.face(size, bold)
	if f == nil {
		return
	}
	// 按可用宽度截断（逐 rune 缩短 + …）
	if maxW > 0 {
		for run := 0; run < 128; run++ {
			wpx := fixedToPx(font.MeasureString(f, s)) / float64(p.s)
			if wpx <= maxW {
				break
			}
			runes := []rune(s)
			if len(runes) <= 2 {
				s = ""
				break
			}
			if string(runes[len(runes)-1]) == "…" {
				runes = runes[:len(runes)-2]
			} else {
				runes = runes[:len(runes)-1]
			}
			s = string(runes) + "…"
		}
		if s == "" {
			return
		}
	}
	if anchor > 0 {
		wu := fixedToPx(font.MeasureString(f, s)) / float64(p.s)
		if anchor == 1 {
			x -= wu / 2
		} else {
			x -= wu
		}
	}
	d := &font.Drawer{Dst: p.img, Src: image.NewUniform(color.RGBA{col.R, col.G, col.B, 0xff}), Face: f, Dot: fixed.P(int(x*float64(p.s)), int(y*float64(p.s)))}
	d.DrawString(s)
}

func fixedToPx(v fixed.Int26_6) float64 { return float64(v) / 64 }

// smoothSample Catmull-Rom 细分（对齐设备面板 uPlot spline / SVG pathBody）。
func smoothSample(coords [][2]float64, sub int) [][2]float64 {
	if len(coords) < 3 || sub < 2 {
		return coords
	}
	out := make([][2]float64, 0, (len(coords)-1)*sub+1)
	for i := 0; i < len(coords)-1; i++ {
		p0 := coords[max2(i-1, 0)]
		p1 := coords[i]
		p2 := coords[i+1]
		p3 := coords[min2(i+2, len(coords)-1)]
		for t := 0; t < sub; t++ {
			f := float64(t) / float64(sub)
			f2 := f * f
			f3 := f2 * f
			x := 0.5 * (2*p1[0] + (-p0[0]+p2[0])*f + (2*p0[0]-5*p1[0]+4*p2[0]-p3[0])*f2 + (-p0[0]+3*p1[0]-3*p2[0]+p3[0])*f3)
			y := 0.5 * (2*p1[1] + (-p0[1]+p2[1])*f + (2*p0[1]-5*p1[1]+4*p2[1]-p3[1])*f2 + (-p0[1]+3*p1[1]-3*p2[1]+p3[1])*f3)
			out = append(out, [2]float64{x, y})
		}
	}
	out = append(out, coords[len(coords)-1])
	return out
}

// areaFill 从折线到基线做逐列填充（x 单调）。
func (p *pen) areaFill(coords [][2]float64, baseline float64, c color.RGBA) {
	for i := 1; i < len(coords); i++ {
		x0, y0 := coords[i-1][0], coords[i-1][1]
		x1, y1 := coords[i][0], coords[i][1]
		if x1 < x0 {
			x0, x1 = x1, x0
			y0, y1 = y1, y0
		}
		x0i, x1i := int(math.Ceil(x0*float64(p.s))), int(math.Floor(x1*float64(p.s)))
		for x := x0i; x <= x1i; x++ {
			if x1i == x0i {
				continue
			}
			frac := (float64(x)/float64(p.s) - x0) / (x1 - x0)
			if frac < 0 {
				frac = 0
			}
			if frac > 1 {
				frac = 1
			}
			yv := y0 + (y1-y0)*frac
			top := int(yv * float64(p.s))
			fillSpan(p.img, x, x+1, top, c)
			for y := top + 1; y <= int(baseline*float64(p.s)); y++ {
				if y >= 0 && y < p.img.Bounds().Dy() {
					fillSpan(p.img, x, x+1, y, c)
				}
			}
		}
	}
}

// ---------------------------------------------------------------------------
// 单序列告警图（邮件 cid 内嵌；形态对齐 BuildAlertSVG + 电子报表统计）
// ---------------------------------------------------------------------------

// BuildAlertPNG 渲染单序列告警图为 PNG：标题（设备名：端口：告警项）+ 值/时间轴
// + 面积折线 + 阈值虚线 + 最新值点 + 底部时间段注脚。
func BuildAlertPNG(p *domain.AlertPayload, width, height int) []byte {
	return renderChartPNG(chartSpec{
		Title:     alertGraphTitle(p),
		Unit:      p.SeriesUnit,
		Threshold: p.Threshold,
		Points:    convertPoints(p.Points),
		Width:     width,
		Height:    height,
	})
}

// chartSpec 是一张告警图的内容描述。
type chartSpec struct {
	Title     string
	Unit      string
	Threshold float64
	Points    []Point
	Width     int
	Height    int
}

// renderChartPNG 单面板渲染主流程。
func renderChartPNG(spec chartSpec) []byte {
	if spec.Width <= 0 {
		spec.Width = 600
	}
	if spec.Height <= 0 {
		spec.Height = 240
	}
	const (
		padL = 56
		padR = 12
		padT = 30
		padB = 34
	)
	plotW := spec.Width - padL - padR
	plotH := spec.Height - padT - padB

	valid := make([]Point, 0, len(spec.Points))
	var minV, maxV float64 = 1e18, -1e18
	var minT, maxT int64 = 1e18, 0
	for _, pt := range spec.Points {
		valid = append(valid, pt) // 全零序列也画零值平线（QueryBatch 已按 Valid 过滤）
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
		if minT > maxT { // 空数据：时间轴复位
			minT, maxT = 0, 3600
		} else {
			maxT = minT + 3600
		}
	}
	if minV > maxV { // 空数据：值轴复位为 0..1
		minV, maxV = 0, 1
	}
	if maxV <= minV {
		maxV = minV + 1
	}
	maxV += (maxV - minV) * 0.08

	pn := newPen(spec.Width, spec.Height)
	// 值轴网格（4 条水平线 + 标签）
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4
		y := padT + float64(plotH) - frac*float64(plotH)
		pn.strokePath([][2]float64{{float64(padL), y}, {float64(spec.Width - padR), y}}, pngGrid, 1)
		pn.text(float64(padL-6), y+3.5, compactNum(minV+frac*(maxV-minV)), pngAxisText, 10, false, 2, 0)
	}
	// 时间轴刻度
	timeFmt := "15:04"
	for i := 0; i <= 4; i++ {
		frac := float64(i) / 4
		x := float64(padL) + frac*float64(plotW)
		ts := minT + int64(frac*float64(maxT-minT))
		pn.strokePath([][2]float64{[2]float64{x, float64(padT)}, [2]float64{x, float64(padT + plotH)}}, pngGrid, 1)
		pn.text(x, float64(spec.Height)-padB+16, time.Unix(ts, 0).Format(timeFmt), pngAxisText, 10, false, 1, 52)
	}
	// 底部注脚：绝对时间段（跨窗口可读）；设备名已入标题，不再重复
	from := time.Unix(minT, 0).Format("01-02 15:04")
	to := time.Unix(maxT, 0).Format("01-02 15:04")
	foot := fmt.Sprintf("%s ~ %s · %d 点", from, to, len(valid))
	pn.text(float64(padL), float64(spec.Height)-6, foot, pngDim, 9.5, false, 0, float64(spec.Width-padL-40))

	// 标题
	pn.text(float64(padL), 16, spec.Title, pngTitle, 12, true, 0, float64(plotW))

	// 数据不足：仅画占位说明
	if len(valid) < 2 {
		pn.text(float64(padL+plotW/2), float64(padT)+float64(plotH)/2, "数据不足", pngDim, 12, false, 1, 0)
		return encodePNG(pn)
	}

	// 数据折线 + 面积
	coords := make([][2]float64, 0, len(valid))
	px := func(ts int64) float64 { return padL + float64(ts-minT)/float64(maxT-minT)*float64(plotW) }
	py := func(v float64) float64 { return padT + float64(plotH) - (v-minV)/(maxV-minV)*float64(plotH) }
	for _, pt := range valid {
		coords = append(coords, [2]float64{px(pt.TS), py(pt.V)})
	}
	pn.areaFill(coords, float64(padT+plotH), pngBlueFill)
	pn.strokePath(coords, pngBlue, 2)

	// 阈值线（红虚线 + 右上标注）
	if th := spec.Threshold; th > minV && th < maxV {
		ty := py(th)
		pn.dashedLine(float64(padL), ty, float64(spec.Width-padR), ty, pngRed, 1.2, 5, 4)
		pn.text(float64(spec.Width-padR), ty-5, "阈值 "+compactNum(th), pngRed, 10, false, 2, 110)
	}

	// 最新值标记点（白描边圆 + 蓝芯）
	last := valid[len(valid)-1]
	pn.fillCircle(px(last.TS), py(last.V), 4.6, color.RGBA{0xff, 0xff, 0xff, 0xff})
	pn.fillCircle(px(last.TS), py(last.V), 3.2, pngBlue)
	return encodePNG(pn)
}

// ---------------------------------------------------------------------------
// 多面板合并图（报表推送；形态对齐 BuildMultiSVG）
// ---------------------------------------------------------------------------

// BuildMultiPNG 把多个序列画进一张 PNG（垂直面板堆叠，共享时间范围，面板头部图例/统计）。
// footer 为最底部注脚（设备/时间窗说明）。
func BuildMultiPNG(panels []MultiPanel, width, panelH int, footer string) []byte {
	if width <= 0 {
		width = 760
	}
	if panelH <= 0 {
		panelH = 240
	}
	valid := make([]MultiPanel, 0, len(panels))
	for _, pn := range panels {
		if len(pn.Points) > 0 || len(pn.Lines) > 0 {
			valid = append(valid, pn)
		}
	}
	if len(valid) == 0 {
		return nil
	}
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
		padH = 55 // 面板头部（标题 16 + 图例 33 + 统计 47）
		padB = 34 // 时间轴带（仅刻度）+ 底注脚
	)
	height := padB + len(valid)*panelH
	pn := newPen(width, height)
	px := func(ts int64) float64 { return padL + float64(ts-minT)/float64(maxT-minT)*float64(width-padL-padR) }

	for i, pn2 := range valid {
		top := padB + i*panelH
		plotT := top + padH
		plotPH := panelH - padH - padB
		// 汇总 min/max（多线遍历）
		var minV, maxV float64 = 1e18, -1e18
		allPanelPts := pn2.Points
		for _, ln := range pn2.Lines {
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
		py := func(v float64) float64 {
			return float64(plotT) + float64(plotPH) - (v-minV)/(maxV-minV)*float64(plotPH)
		}

		// 标题与最新值（单线时）
		pn.text(float64(padL), float64(top+14), pn2.Title, pngTitle, 12, true, 0, float64(width-padL-padR-120))
		if len(pn2.Lines) == 0 && len(pn2.Points) > 0 {
			last := pn2.Points[len(pn2.Points)-1]
			pn.text(float64(width-padR), float64(top+14), CompactUnit(last.V, pn2.Unit), pngBlue, 11, true, 2, 110)
		}

		// 网格 + 值轴
		for j := 0; j <= 4; j++ {
			frac := float64(j) / 4
			y := float64(plotT) + float64(plotPH) - frac*float64(plotPH)
			pn.strokePath([][2]float64{{float64(padL), y}, {float64(width - padR), y}}, pngGrid, 1)
			pn.text(float64(padL-6), y+3.5, compactNum(minV+frac*(maxV-minV)), pngAxisText, 10, false, 2, 0)
		}
		// 时间刻度（每面板独立）
		for j := 0; j <= 4; j++ {
			frac := float64(j) / 4
			x := padL + frac*float64(width-padL-padR)
			pn.strokePath([][2]float64{{x, float64(plotT)}, {x, float64(plotT + plotPH)}}, pngGrid, 1)
			ts := minT + int64(frac*float64(maxT-minT))
			pn.text(x, float64(plotT+plotPH+14), time.Unix(ts, 0).Format("15:04"), pngAxisText, 10, false, 1, 52)
		}

		// 绘制线（多线或单线兼容）
		lines := pn2.Lines
		if len(lines) == 0 && len(pn2.Points) > 0 {
			lines = []PanelLine{{Label: "", Points: pn2.Points}}
		}
		if len(lines) == 0 || len(lines[0].Points) < 2 {
			pn.text(float64(padL+(width-padL-padR)/2), float64(plotT)+float64(plotPH)/2, "数据不足", pngDim, 12, false, 1, 0)
			continue
		}
		for li, ln := range lines {
			col := ln.Color
			ci := 0
			if col == "" {
				ci = li % len(panelColors)
				col = panelColors[ci]
			} else {
				for j, pc := range panelColors {
					if pc == col {
						ci = j
						break
					}
				}
			}
			srcCol := hexToRGBA(col)
			coords := make([][2]float64, 0, len(ln.Points))
			for _, pt := range ln.Points {
				coords = append(coords, [2]float64{px(pt.TS), py(pt.V)})
			}
			dense := coords
			if ln.Smooth {
				dense = smoothSample(coords, 4)
			}
			fillCol := srcCol
			fillCol.A = 0x2e
			pn.areaFill(dense, float64(plotT+plotPH), fillCol)
			pn.strokePath(dense, srcCol, 2)
			lastPt := ln.Points[len(ln.Points)-1]
			pn.fillCircle(px(lastPt.TS), py(lastPt.V), 3.8, color.RGBA{0xff, 0xff, 0xff, 0xff})
			pn.fillCircle(px(lastPt.TS), py(lastPt.V), 2.6, srcCol)
		}

		// 图例统计行：色块 + 线名 + 当前/均/峰
		plotW := width - padL - padR
		cellW := plotW / len(lines)
		for li, ln := range lines {
			col := ln.Color
			if col == "" {
				col = panelColors[li%len(panelColors)]
			}
			swc := hexToRGBA(col)
			cur, avg, mx := "-", "-", "-"
			if n := len(ln.Points); n > 0 {
				var sum, mv float64 = 0, -1e18
				for _, pt := range ln.Points {
					sum += pt.V
					if pt.V > mv {
						mv = pt.V
					}
				}
				cur = CompactUnit(ln.Points[n-1].V, pn2.Unit)
				avg = CompactUnit(sum/float64(n), pn2.Unit)
				mx = CompactUnit(mv, pn2.Unit)
			}
			lx := padL + li*cellW
			// 色块（8×8）
			for dy := 0; dy < 8; dy++ {
				fillSpan(pn.img, lx*pn.s, (lx+8)*pn.s, (top+25+dy)*pn.s, swc)
			}
			pn.text(float64(lx+12), float64(top+33), chopRune(ln.Label, 16), pngTitle, 11, false, 0, float64(cellW-16))
			pn.text(float64(lx+12), float64(top+47), cur+" / 均 "+avg+" / 峰 "+mx, pngAxisText, 10, false, 0, float64(cellW-16))
		}
	}
	// 底部注脚
	if strings.TrimSpace(footer) != "" {
		pn.text(float64(padL), float64(height-6), footer, pngDim, 9.5, false, 0, float64(width-padL-40))
	}
	return encodePNG(pn)
}

// chopRune 按 rune 截断（多字节安全，对应 SVG truncate 的图形版）。
func chopRune(s string, n int) string {
	if len([]rune(s)) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

// hexToRGBA "#3b82f6" → RGBA。
func hexToRGBA(s string) color.RGBA {
	if strings.HasPrefix(s, "#") && len(s) == 7 {
		var v [3]uint8
		for i := 0; i < 3; i++ {
			fmt.Sscanf(s[1+2*i:1+2*i+2], "%02x", &v[i])
		}
		return color.RGBA{v[0], v[1], v[2], 0xff}
	}
	return pngBlue
}

// encodePNG 2x 降采样（盒滤波）后编码 PNG。
func encodePNG(pn *pen) []byte {
	out := downscale(pn)
	var buf bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&buf, out); err != nil {
		return nil
	}
	return buf.Bytes()
}

// downscale 以 2x2 均值把超采样画布降回目标尺寸（抗锯齿）。
func downscale(pn *pen) *image.RGBA {
	w, h := pn.img.Bounds().Dx(), pn.img.Bounds().Dy()
	ow, oh := w/pn.s, h/pn.s
	out := image.NewRGBA(image.Rect(0, 0, ow, oh))
	src := pn.img.Pix
	for y := 0; y < oh; y++ {
		for x := 0; x < ow; x++ {
			var r, g, b, a, n int
			for dy := 0; dy < pn.s; dy++ {
				for dx := 0; dx < pn.s; dx++ {
					off := ((y*pn.s+dy)*w + (x*pn.s + dx)) * 4
					r += int(src[off])
					g += int(src[off+1])
					b += int(src[off+2])
					a += int(src[off+3])
					n++
				}
			}
			off := out.PixOffset(x, y)
			out.Pix[off] = uint8(r / n)
			out.Pix[off+1] = uint8(g / n)
			out.Pix[off+2] = uint8(b / n)
			out.Pix[off+3] = uint8(a / n)
		}
	}
	return out
}
