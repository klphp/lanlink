package tray

import (
	"bytes"
	"image/png"
	"testing"
)

func TestIconBytesForWindowsSet(t *testing.T) {
	for _, s := range []State{StateIdle, StateOnline, StateMirroring, StateCaptured} {
		b, err := IconBytesFor(s, true)
		if err != nil || len(b) == 0 {
			t.Fatalf("%s windows 图标读取失败: %v", s, err)
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Fatalf("%s windows 图标不是合法 PNG: %v", s, err)
		}
		// 主体应为白色、描边应为深色：至少存在一个白色像素
		white := 0
		bd := img.Bounds()
		for y := bd.Min.Y; y < bd.Max.Y; y++ {
			for x := bd.Min.X; x < bd.Max.X; x++ {
				r, g, bb, a := img.At(x, y).RGBA()
				if a > 0 && r>>8 > 240 && g>>8 > 240 && bb>>8 > 240 {
					white++
				}
			}
		}
		if white == 0 {
			t.Fatalf("%s windows 图标没有白色主体（深色任务栏看不清）", s)
		}
		tb, err := IconBytesFor(s, false)
		if err != nil || len(tb) == 0 {
			t.Fatalf("%s 模板图读取失败: %v", s, err)
		}
	}
}
