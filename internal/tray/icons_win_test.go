package tray

import (
	"bytes"
	"encoding/binary"
	"image/png"
	"testing"
)

// Windows 图标是 ICO 容器（内含 16×16 + 32×32 两档 PNG），wails 按目录项尺寸挑一档。
func TestWindowsIconICO(t *testing.T) {
	for _, s := range []State{StateIdle, StateOnline, StateMirroring, StateCaptured} {
		for _, darkTaskbar := range []bool{true, false} {
			b, err := WindowsIcon(s, darkTaskbar)
			if err != nil || len(b) == 0 {
				t.Fatalf("%s darkTaskbar=%v 图标读取失败: %v", s, darkTaskbar, err)
			}
			if len(b) < 6 || b[0] != 0 || b[1] != 0 || b[2] != 1 || b[3] != 0 {
				t.Fatalf("%s darkTaskbar=%v 不是 ICO 头: % x", s, darkTaskbar, b[:6])
			}
			count := int(binary.LittleEndian.Uint16(b[4:6]))
			if count != 2 {
				t.Fatalf("%s darkTaskbar=%v ICO 条目数 = %d，期望 2（16 与 32）", s, darkTaskbar, count)
			}
			sizes := map[int]bool{}
			for i := 0; i < count; i++ {
				off := 6 + i*16
				w := int(b[off])
				h := int(b[off+1])
				size := int(binary.LittleEndian.Uint32(b[off+8 : off+12]))
				imgOff := int(binary.LittleEndian.Uint32(b[off+12 : off+16]))
				if imgOff+size > len(b) {
					t.Fatalf("%s darkTaskbar=%v 条目 %d 越界", s, darkTaskbar, i)
				}
				img, err := png.Decode(bytes.NewReader(b[imgOff : imgOff+size]))
				if err != nil {
					t.Fatalf("%s darkTaskbar=%v 条目 %d PNG 解码失败: %v", s, darkTaskbar, i, err)
				}
				bd := img.Bounds()
				if bd.Dx() != w || bd.Dy() != h {
					t.Fatalf("%s darkTaskbar=%v 条目 %d 声明的 %dx%d 与实际图 %dx%d 不一致", s, darkTaskbar, i, w, h, bd.Dx(), bd.Dy())
				}
				sizes[w] = true
				// 主体色：深色任务栏版应为白主体，浅色任务栏版应为深主体
				white, darkN := 0, 0
				for y := bd.Min.Y; y < bd.Max.Y; y++ {
					for x := bd.Min.X; x < bd.Max.X; x++ {
						r, g, bb, a := img.At(x, y).RGBA()
						if a == 0 {
							continue
						}
						if r>>8 > 200 && g>>8 > 200 && bb>>8 > 200 {
							white++
						} else if r>>8 < 80 && g>>8 < 80 && bb>>8 < 80 {
							darkN++
						}
					}
				}
				if darkTaskbar && white == 0 {
					t.Fatalf("%s %dx%d 深色任务栏版没有白色主体", s, w, h)
				}
				if !darkTaskbar && darkN == 0 {
					t.Fatalf("%s %dx%d 浅色任务栏版没有深色主体", s, w, h)
				}
			}
			if !sizes[16] || !sizes[32] {
				t.Fatalf("%s darkTaskbar=%v ICO 尺寸 = %v，期望含 16 与 32", s, darkTaskbar, sizes)
			}
		}
	}
}
