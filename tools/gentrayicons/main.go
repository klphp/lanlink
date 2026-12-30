// gentrayicons 生成托盘图标四态 PNG。
//
// 用法（在仓库根执行）：
//
//	go run ./tools/gentrayicons
//
// 输出：
//
//	internal/tray/icons/*.png                32×32 纯黑 + alpha，macOS 模板图（系统会反相）
//	internal/tray/icons/win/16/dark/*.png    16×16 白色主体 + 1px 深色描边（Windows 深色任务栏）
//	internal/tray/icons/win/16/light/*.png   16×16 深色主体 + 1px 浅色描边（Windows 浅色任务栏）
//	internal/tray/icons/win/32/dark/*.png    同上，32×32（高 DPI 用）
//	internal/tray/icons/win/32/light/*.png
//
// 为什么 Windows 单独出 16px：Windows 托盘在 100% DPI 下按 16×16 显示，
// 把 32px 图交给系统缩小会把细线糊掉，所以小尺寸直接按 16px 画、线宽加到 3px，
// 用「实心主体 + 镂空图案」代替细线描边，保证 16px 下一眼能分辨四态。
// macOS 那套形状保持不变。
//
// 四态（对应原型 ⑤ 托盘图标）：
//
//	idle        空闲：空心圆环（未配对/无设备）
//	online      在线：实心圆 + 中心镂空
//	mirroring   正在镜像：圆 + 向右的箭头
//	captured    正在被截屏：圆 + 中心小方块（取景框）
package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

// macSize 是 macOS 模板图的固定边长（与历史版本一致，别改）。
const macSize = 32

type state struct {
	name string
	draw func(img *image.NRGBA)
}

func main() {
	outDir := filepath.Join("internal", "tray", "icons")
	if len(os.Args) > 1 {
		outDir = os.Args[1]
	}

	states := []state{
		{"idle", drawIdle},
		{"online", drawOnline},
		{"mirroring", drawMirroring},
		{"captured", drawCaptured},
	}

	// macOS 模板图：纯黑 + 透明底，32×32
	writeMacSet(outDir, states)

	// Windows：16 与 32 两档，深色任务栏用白主体 + 深描边，浅色任务栏用深主体 + 浅描边。
	for _, size := range []int{16, 32} {
		writeWinSet(filepath.Join(outDir, "win", fmt.Sprint(size), "dark"), size, states,
			color.NRGBA{255, 255, 255, 255}, color.NRGBA{24, 24, 24, 255})
		writeWinSet(filepath.Join(outDir, "win", fmt.Sprint(size), "light"), size, states,
			color.NRGBA{24, 24, 24, 255}, color.NRGBA{255, 255, 255, 255})
	}
}

// ---------- macOS 模板图（沿用原实现） ----------

var ink = color.NRGBA{0, 0, 0, 255}

func writeMacSet(dir string, states []state) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "建目录失败 %s: %v\n", dir, err)
		os.Exit(1)
	}
	for _, st := range states {
		img := image.NewNRGBA(image.Rect(0, 0, macSize, macSize))
		ink = color.NRGBA{0, 0, 0, 255}
		st.draw(img)
		writePNG(filepath.Join(dir, st.name+".png"), img)
	}
}

func set(img *image.NRGBA, x, y int) {
	if x < 0 || y < 0 || x >= macSize || y >= macSize {
		return
	}
	img.SetNRGBA(x, y, ink)
}

func clear(img *image.NRGBA, x, y int) {
	if x < 0 || y < 0 || x >= macSize || y >= macSize {
		return
	}
	img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
}

// ring 画一个圆环：lw 为线宽（像素）。
func ring(img *image.NRGBA, r, lw float64) {
	cx, cy := (macSize-1)/2.0, (macSize-1)/2.0
	for y := 0; y < macSize; y++ {
		for x := 0; x < macSize; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			d := dx*dx + dy*dy
			rOut := r + lw/2
			rIn := r - lw/2
			if d <= rOut*rOut && d >= rIn*rIn {
				set(img, x, y)
			}
		}
	}
}

// disc 画实心圆。
func disc(img *image.NRGBA, r float64) {
	cx, cy := (macSize-1)/2.0, (macSize-1)/2.0
	for y := 0; y < macSize; y++ {
		for x := 0; x < macSize; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			if dx*dx+dy*dy <= r*r {
				set(img, x, y)
			}
		}
	}
}

func drawIdle(img *image.NRGBA) { ring(img, 10, 2.5) }

func drawOnline(img *image.NRGBA) {
	disc(img, 11)
	for y := 0; y < macSize; y++ {
		for x := 0; x < macSize; x++ {
			dx, dy := float64(x)-15.5, float64(y)-15.5
			if dx*dx+dy*dy <= 4.5*4.5 {
				clear(img, x, y)
			}
		}
	}
}

func drawMirroring(img *image.NRGBA) {
	ring(img, 11, 2.5)
	// 向右的箭头：横杆 + 箭头两撇
	for x := 11; x <= 20; x++ {
		set(img, x, 15)
		set(img, x, 16)
	}
	for i := 0; i <= 4; i++ {
		set(img, 17+i, 15-i)
		set(img, 17+i, 16+i)
	}
}

func drawCaptured(img *image.NRGBA) {
	ring(img, 11, 2.5)
	// 中心取景框（小方块，四角实、中间空）
	for y := 11; y <= 20; y++ {
		for x := 11; x <= 20; x++ {
			if x == 11 || x == 20 || y == 11 || y == 20 {
				set(img, x, y)
			}
		}
	}
}

// ---------- Windows 图标：16 / 32 两档，实心主体 + 镂空图案 ----------

// winBodyR 是主体圆半径（相对边长 16 的倍数）。
const winBodyR = 5.6

func writeWinSet(dir string, size int, states []state, body, outline color.NRGBA) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		fmt.Fprintf(os.Stderr, "建目录失败 %s: %v\n", dir, err)
		os.Exit(1)
	}
	for _, st := range states {
		mask := image.NewNRGBA(image.Rect(0, 0, size, size))
		drawWin(st.name, mask, size)

		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		at := func(x, y int) bool {
			if x < 0 || y < 0 || x >= size || y >= size {
				return false
			}
			return mask.NRGBAAt(x, y).A > 0
		}
		c := (float64(size) - 1) / 2
		outer := winBodyR * float64(size) / 16
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if at(x, y) {
					img.SetNRGBA(x, y, body)
					continue
				}
				if math.Hypot(float64(x)-c, float64(y)-c) > outer {
					// 只描外轮廓，不描内部镂空（否则镂空会被描边糊成一团）
					edge := false
					for dy := -1; dy <= 1 && !edge; dy++ {
						for dx := -1; dx <= 1; dx++ {
							if dx == 0 && dy == 0 {
								continue
							}
							if at(x+dx, y+dy) {
								edge = true
								break
							}
						}
					}
					if edge {
						img.SetNRGBA(x, y, outline)
					}
				}
			}
		}
		writePNG(filepath.Join(dir, st.name+".png"), img)
	}
}

func winSolid(img *image.NRGBA, x, y int) {
	if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
		return
	}
	img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 255})
}

func winClear(img *image.NRGBA, x, y int) {
	if x < 0 || y < 0 || x >= img.Bounds().Dx() || y >= img.Bounds().Dy() {
		return
	}
	img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
}

// drawWin 按边长 size 画 Windows 版形状：实心主体 + 镂空图案（idle 例外：实心环）。
func drawWin(name string, img *image.NRGBA, size int) {
	u := float64(size) / 16
	c := (float64(size) - 1) / 2
	bodyR := winBodyR * u

	if name == "idle" {
		// 实心环：外径 winBodyR、环宽 ≥3px（16px 下 3px）
		lw := math.Max(3, 1.9*u)
		rOut := bodyR
		rIn := rOut - lw
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				d := math.Hypot(float64(x)-c, float64(y)-c)
				if d <= rOut && d >= rIn {
					winSolid(img, x, y)
				}
			}
		}
		return
	}

	// 其余三态：实心圆底，再抠出图案
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			if math.Hypot(float64(x)-c, float64(y)-c) <= bodyR {
				winSolid(img, x, y)
			}
		}
	}
	switch name {
	case "online":
		// 中心小孔（16px 下约 4px 直径）
		holeR := math.Max(2.0, 1.35*u)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				if math.Hypot(float64(x)-c, float64(y)-c) <= holeR {
					winClear(img, x, y)
				}
			}
		}
	case "mirroring":
		// 镂空右箭头：横杆 + 箭头
		bar := math.Max(2, 1.25*u)
		tail := c - 3.2*u
		tip := c + 3.6*u
		neck := c + 0.2*u
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				fx, fy := float64(x), float64(y)
				inBar := math.Abs(fy-c) <= bar/2 && fx >= tail && fx <= neck
				inHead := fx >= neck && fx <= tip && math.Abs(fy-c) <= (tip-fx)*1.15
				if inBar || inHead {
					winClear(img, x, y)
				}
			}
		}
	case "captured":
		// 镂空取景框
		half := 2.8 * u
		th := math.Max(1.6, 1.1*u)
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				dx := math.Abs(float64(x) - c)
				dy := math.Abs(float64(y) - c)
				inBox := dx <= half && dy <= half
				inner := dx <= half-th && dy <= half-th
				if inBox && !inner {
					winClear(img, x, y)
				}
			}
		}
	}
}

func writePNG(path string, img *image.NRGBA) {
	f, err := os.Create(path)
	if err != nil {
		fmt.Fprintf(os.Stderr, "创建 %s 失败: %v\n", path, err)
		os.Exit(1)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		fmt.Fprintf(os.Stderr, "编码 %s 失败: %v\n", path, err)
		os.Exit(1)
	}
	if err := f.Close(); err != nil {
		fmt.Fprintf(os.Stderr, "关闭 %s 失败: %v\n", path, err)
		os.Exit(1)
	}
	fmt.Printf("写入 %s\n", path)
}
