package alerting

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"

	"go-mon/internal/domain"
)

func TestBuildAlertPNG(t *testing.T) {
	pts := make([]domain.AlertPoint, 0, 60)
	for i := 0; i < 60; i++ {
		pts = append(pts, domain.AlertPoint{TS: int64(1700000000 + i*60), V: float64(i%20) + 30})
	}
	p := &domain.AlertPayload{RuleName: "出方向带宽利用率过高", Instance: "GE0/0/0", DeviceName: "核心交换机", Threshold: 45, SeriesUnit: "%", Points: pts}
	data := BuildAlertPNG(p, 600, 240)
	if len(data) == 0 || !bytes.HasPrefix(data, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("BuildAlertPNG 应输出 PNG 字节流，got %d bytes", len(data))
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("PNG 解码失败: %v", err)
	}
	if got := img.Bounds().Dx(); got != 600 {
		t.Fatalf("PNG width = %d, want 600", got)
	}
	// 存在蓝色绘图像素（折线一点在图中着色）
	if !hasColor(img, pngBlue) {
		t.Fatal("PNG 中应存在折线蓝色像素")
	}
	// 空数据：占位图仍可解码
	empty := BuildAlertPNG(&domain.AlertPayload{RuleName: "x"}, 0, 0)
	if len(empty) == 0 || !bytes.HasPrefix(empty, []byte{0x89, 'P', 'N', 'G'}) {
		t.Fatalf("空数据应仍产出有效 PNG")
	}
}

func TestBuildMultiPNG(t *testing.T) {
	pts := make([]Point, 0, 30)
	for i := 0; i < 30; i++ {
		pts = append(pts, Point{TS: int64(1700000000 + i*120), V: float64(i)})
	}
	panels := []MultiPanel{
		{Title: "上行 GE0/0/0", Unit: "bps", Lines: []PanelLine{
			{Label: "ifHCInOctets", Color: "#3b82f6", Points: pts},
			{Label: "ifHCOutOctets", Points: pts},
		}},
		{Title: "CPU", Lines: []PanelLine{{Label: "load", Points: pts}}},
	}
	// 2 面板 + padB 34：总高 = 34 + 2*240 = 514
	data := BuildMultiPNG(panels, 760, 240, "设备 核心交换机 · 2025-01-01 12:00 ~ 13:00")
	if len(data) == 0 {
		t.Fatal("BuildMultiPNG 应有输出")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("PNG 解码失败: %v", err)
	}
	if img.Bounds().Dy() != 34+len(panels)*240 {
		t.Fatalf("PNG 高度 = %d, want %d", img.Bounds().Dy(), 34+len(panels)*240)
	}
	// 两个不同颜色（多线显式色 + 面板色池）都应出现在图中
	foundGreen := false
	for _, y := range []int{150, 170, 250} {
		for x := 100; x < 700; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if r>>8 == 0x10 && g>>8 == 0xb9 && b>>8 == 0x81 { // #10b981
				foundGreen = true
			}
		}
	}
	if !foundGreen {
		t.Fatal("多线图例第二线应使用面板色池绿色")
	}
}

// hasColor 判断图中是否出现与目标一致的（非白）颜色。
func hasColor(img image.Image, want color.RGBA) bool {
	bounds := img.Bounds()
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, _ := img.At(x, y).RGBA()
			if uint8(r>>8) == want.R && uint8(g>>8) == want.G && uint8(b>>8) == want.B {
				return true
			}
		}
	}
	return false
}
