// tray.go：把纯数据的菜单模型接到 Wails 的 SystemTray 上。
//
// 这里只做三件事：
//   1. 建托盘、设四态图标（macOS 用模板图，Windows 用普通图标）与 tooltip
//   2. 用 BuildMenu 的结果生成 application.Menu，并把每项的回调绑上
//   3. 暴露 SetState 供将来（镜像/被截屏）切换图标；本包不认识任何设备/网络

package tray

import (
	"embed"
	"fmt"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// 图标由 tools/gentrayicons 生成后提交在 icons/ 下。
//
//go:embed icons/*.png icons/win/*.png
var iconFS embed.FS

// State 是托盘四态（对应原型 ⑤）。
type State string

const (
	StateIdle      State = "idle"      // 空闲（没有设备在线）
	StateOnline    State = "online"    // 在线
	StateMirroring State = "mirroring" // 正在镜像
	StateCaptured  State = "captured"  // 正在被截屏
)

// Tooltip 返回状态对应的提示文案。
func (s State) Tooltip() string {
	switch s {
	case StateIdle:
		return "LanLink（空闲）"
	case StateOnline:
		return "LanLink（在线）"
	case StateMirroring:
		return "LanLink（正在镜像）"
	case StateCaptured:
		return "LanLink（正在被截屏）"
	default:
		return "LanLink"
	}
}

// IconBytes 返回状态对应的 PNG 字节（按当前平台选套：macOS 模板图，其它平台白/深描边）。
func IconBytes(s State) ([]byte, error) {
	return IconBytesFor(s, !isMac())
}

// IconBytesFor 返回指定风格的图标字节：windows=true 用 icons/win/（白色主体 + 深色描边），
// false 用 icons/（纯黑模板图）。icon 缺失返回错误，不静默给空图标。
func IconBytesFor(s State, windows bool) ([]byte, error) {
	path := fmt.Sprintf("icons/%s.png", s)
	if windows {
		path = fmt.Sprintf("icons/win/%s.png", s)
	}
	b, err := iconFS.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("托盘图标 %s 缺失：%w", path, err)
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("托盘图标 %s 是空文件", path)
	}
	return b, nil
}

// Tray 持有 Wails 的 SystemTray 与当前状态。
type Tray struct {
	mu    sync.Mutex
	model Model
	raw   *application.SystemTray
	state State
}

// New 创建托盘并应用初始状态（StateIdle）。
//
// app 是 Wails 的 App（通常在 main.go 里 application.New 之后传入）；
// 回调都在 model 里，tray 自己不做任何业务。
func New(app *application.App, m Model) *Tray {
	t := &Tray{model: m, state: StateIdle}
	raw := app.SystemTray.New()
	t.raw = raw
	raw.SetMenu(t.buildWailsMenu())
	if err := t.applyState(StateIdle); err != nil {
		// 图标读不到不该让应用起不来，但要留下原因
		fmt.Printf("[tray] 初始图标设置失败：%v\n", err)
	}
	return t
}

// SetState 切换托盘状态（图标 + tooltip）。
func (t *Tray) SetState(s State) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.applyState(s)
}

// State 返回当前状态。
func (t *Tray) State() State {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.state
}

// Refresh 用新的 Model 重建菜单（设备上线/共享目录变化时调用）。
func (t *Tray) Refresh(m Model) {
	t.mu.Lock()
	t.model = m
	raw := t.raw
	t.mu.Unlock()
	if raw != nil {
		raw.SetMenu(t.buildWailsMenu())
	}
}

// applyState 调用方持锁。
func (t *Tray) applyState(s State) error {
	if t.raw == nil {
		return fmt.Errorf("托盘尚未创建")
	}
	// macOS 菜单栏用模板图（单色自动反相）；其它平台用普通图标（白主体 + 深描边，深色任务栏也看得清）。
	if isMac() {
		b, err := IconBytesFor(s, false)
		if err != nil {
			return err
		}
		t.raw.SetTemplateIcon(b)
	} else {
		b, err := IconBytesFor(s, true)
		if err != nil {
			return err
		}
		t.raw.SetIcon(b)
	}
	t.raw.SetTooltip(s.Tooltip())
	t.state = s
	return nil
}

// buildWailsMenu 把纯数据菜单转成 application.Menu。
func (t *Tray) buildWailsMenu() *application.Menu {
	t.mu.Lock()
	model := t.model
	t.mu.Unlock()

	menu := application.NewMenu()
	fillWailsMenu(menu, BuildMenu(model))
	return menu
}

// fillWailsMenu 递归填菜单项。
func fillWailsMenu(menu *application.Menu, items []Item) {
	for _, it := range items {
		switch {
		case it.IsSeparator:
			menu.AddSeparator()
		case it.IsStatus:
			mi := menu.Add(it.Label)
			mi.SetEnabled(false)
		case it.HasSubmenu:
			sub := application.NewMenu()
			fillWailsMenu(sub, it.Children)
			mi := application.NewSubmenu(it.Label, sub)
			mi.SetEnabled(it.Enabled)
			menu.Append(application.NewMenuFromItems(mi))
			if it.Action != nil {
				act := it.Action
				mi.OnClick(func(*application.Context) { act() })
			}
		default:
			var mi *application.MenuItem
			if it.Radio {
				mi = menu.AddRadio(it.Label, it.Checked)
			} else {
				mi = menu.Add(it.Label)
			}
			mi.SetEnabled(it.Enabled)
			if it.Action != nil {
				act := it.Action
				mi.OnClick(func(*application.Context) { act() })
			}
		}
	}
}
