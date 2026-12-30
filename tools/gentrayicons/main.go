// gentrayicons 生成托盘图标四态 PNG（32×32、单色 + 透明底）。
//
// 用法（在仓库根执行）：
//
//	go run ./tools/gentrayicons
//
// 输出两套：
//
//	internal/tray/icons/*.png      纯黑 + alpha，macOS 模板图（系统会反相）
//	internal/tray/icons/win/*.png  白色主体 + 1px 深色描边，Windows 普通图标（深/浅任务栏都能辨认）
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
	"os"
	"path/filepath"
)

const size = 32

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

	writeSet := func(dir string, render func(state) *image.NRGBA) {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			fmt.Fprintf(os.Stderr, "建目录失败 %s: %v\n", dir, err)
			os.Exit(1)
		}
		for _, st := range states {
			img := render(st)
			path := filepath.Join(dir, st.name+".png")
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
	}

	// macOS 模板图：纯黑 + 透明底
	writeSet(outDir, func(st state) *image.NRGBA {
		img := image.NewNRGBA(image.Rect(0, 0, size, size))
		ink = color.NRGBA{0, 0, 0, 255}
		st.draw(img)
		return img
	})

	// Windows 普通图标：白色主体 + 深色描边（1px 八邻域膨胀），深/浅任务栏都看得清
	writeSet(filepath.Join(outDir, "win"), func(st state) *image.NRGBA {
		mask := image.NewNRGBA(image.Rect(0, 0, size, size))
		ink = color.NRGBA{0, 0, 0, 255}
		st.draw(mask)
		out := image.NewNRGBA(image.Rect(0, 0, size, size))
		at := func(x, y int) bool {
			if x < 0 || y < 0 || x >= size || y >= size {
				return false
			}
			return mask.NRGBAAt(x, y).A > 0
		}
		for y := 0; y < size; y++ {
			for x := 0; x < size; x++ {
				switch {
				case at(x, y):
					out.SetNRGBA(x, y, color.NRGBA{255, 255, 255, 255})
				default:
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
						out.SetNRGBA(x, y, color.NRGBA{32, 32, 32, 255})
					}
				}
			}
		}
		return out
	})
}

var ink = color.NRGBA{0, 0, 0, 255}

func set(img *image.NRGBA, x, y int) {
	if x < 0 || y < 0 || x >= size || y >= size {
		return
	}
	img.SetNRGBA(x, y, ink)
}

func clear(img *image.NRGBA, x, y int) {
	if x < 0 || y < 0 || x >= size || y >= size {
		return
	}
	img.SetNRGBA(x, y, color.NRGBA{0, 0, 0, 0})
}

// ring 画一个圆环：lw 为线宽（像素）。
func ring(img *image.NRGBA, r, lw float64) {
	cx, cy := (size-1)/2.0, (size-1)/2.0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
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
	cx, cy := (size-1)/2.0, (size-1)/2.0
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
			dx, dy := float64(x)-cx, float64(y)-cy
			if dx*dx+dy*dy <= r*r {
				set(img, x, y)
			}
		}
	}
}

func drawIdle(img *image.NRGBA) {
	ring(img, 10, 2.5)
}

func drawOnline(img *image.NRGBA) {
	disc(img, 11)
	for y := 0; y < size; y++ {
		for x := 0; x < size; x++ {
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
