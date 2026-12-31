package window

import (
	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/klphp/lanlink/internal/config"
)

// cornerMargin 浮窗离屏幕工作区边缘留的距离，避开 Dock / 任务栏。
const cornerMargin = 24

// applyCorner 按 config 的 position 字段把窗口定位到主屏工作区角落。
//
// 坐标必须由 Go 侧按主屏工作区算（别在前端猜屏幕尺寸）：macOS 的
// work area 已经扣掉了菜单栏和 Dock，Windows 扣掉了任务栏。
func applyCorner(opts *application.WebviewWindowOptions, def config.Window) {
	if def.Position == "" || opts == nil {
		return
	}
	screen := primaryScreen()
	if screen == nil {
		return
	}
	wa := screen.WorkArea
	if wa.Width == 0 || wa.Height == 0 {
		wa = screen.Bounds
	}
	margin := def.Margin
	if margin <= 0 {
		margin = cornerMargin
	}
	w, h := def.Width, def.Height
	if w <= 0 {
		w = opts.Width
	}
	if h <= 0 {
		h = opts.Height
	}

	var x, y int
	switch def.Position {
	case "bottom-right":
		x = wa.X + wa.Width - w - margin
		y = wa.Y + wa.Height - h - margin
	case "bottom-left":
		x = wa.X + margin
		y = wa.Y + wa.Height - h - margin
	case "top-right":
		x = wa.X + wa.Width - w - margin
		y = wa.Y + margin
	case "top-left":
		x = wa.X + margin
		y = wa.Y + margin
	default:
		return
	}
	opts.X = x
	opts.Y = y
	opts.InitialPosition = application.WindowXY
}

// primaryScreen 当前主屏（没有屏幕信息时返回 nil，调用方退回默认位置）。
func primaryScreen() *application.Screen {
	var scr *application.Screen
	if app := application.Get(); app != nil && app.Screen != nil {
		scr = app.Screen.GetPrimary()
	}
	return scr
}
