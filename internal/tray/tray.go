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
//go:embed icons/*.png icons/win/16/*/*.png icons/win/32/*/*.png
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

// IconBytes 返回状态对应的模板图 PNG 字节（macOS 菜单栏用，系统会反相）。
func IconBytes(s State) ([]byte, error) {
	return readIcon(fmt.Sprintf("icons/%s.png", s))
}

// WindowsIcon 返回 Windows 托盘用的 ICO 字节：内含 16×16 与 32×32 两档 PNG，
// Windows 在 100% DPI 下按 16×16 取图（wails 的 iconResourceData 会按 SM_CXSMICON 选最合适那档）。
// darkTaskbar=true 取白主体 + 深描边（深色任务栏看得清），false 取深主体 + 浅描边（浅色任务栏）。
func WindowsIcon(s State, darkTaskbar bool) ([]byte, error) {
	set := "light"
	if darkTaskbar {
		set = "dark"
	}
	var entries []icoEntry
	for _, size := range []int{16, 32} {
		b, err := readIcon(fmt.Sprintf("icons/win/%d/%s/%s.png", size, set, s))
		if err != nil {
			return nil, err
		}
		entries = append(entries, icoEntry{width: size, height: size, png: b})
	}
	return buildICO(entries), nil
}

func readIcon(path string) ([]byte, error) {
	b, err := iconFS.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("托盘图标 %s 缺失：%w", path, err)
	}
	if len(b) == 0 {
		return nil, fmt.Errorf("托盘图标 %s 是空文件", path)
	}
	return b, nil
}

// icoEntry 是一张打进 ICO 的 PNG（32bpp，Windows Vista+ 支持 ICO 内嵌 PNG）。
type icoEntry struct {
	width, height int
	png           []byte
}

// buildICO 把若干 PNG 按 ICO 容器格式拼起来（ICONDIR + ICONDIRENTRY[] + 图片数据）。
// wails 通过 ICO 目录项里的尺寸挑图，所以每个条目都要写对宽高。
func buildICO(entries []icoEntry) []byte {
	const (
		headerSize = 6
		entrySize  = 16
	)
	total := headerSize + entrySize*len(entries)
	for _, e := range entries {
		total += len(e.png)
	}
	out := make([]byte, 0, total)
	le16 := func(v uint16) { out = append(out, byte(v), byte(v>>8)) }
	le32 := func(v uint32) {
		out = append(out, byte(v), byte(v>>8), byte(v>>16), byte(v>>24))
	}
	le16(0) // reserved
	le16(1) // type = icon
	le16(uint16(len(entries)))

	offset := uint32(headerSize + entrySize*len(entries))
	for _, e := range entries {
		w, h := byte(e.width), byte(e.height)
		if e.width >= 256 {
			w = 0
		}
		if e.height >= 256 {
			h = 0
		}
		out = append(out, w, h, 0, 0) // 宽、高、调色板数、保留
		le16(1)                       // planes
		le16(32)                      // bit count
		le32(uint32(len(e.png)))      // 数据长度
		le32(offset)                  // 数据偏移
		offset += uint32(len(e.png))
	}
	for _, e := range entries {
		out = append(out, e.png...)
	}
	return out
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
	// macOS 菜单栏用模板图（单色自动反相）。
	// Windows 用 ICO：浅色任务栏给深主体图（SetIcon），深色任务栏给白主体图（SetDarkModeIcon），
	// wails 会在系统主题变化时自己在两者间切换。
	if isMac() {
		b, err := IconBytes(s)
		if err != nil {
			return err
		}
		t.raw.SetTemplateIcon(b)
	} else {
		light, err := WindowsIcon(s, false)
		if err != nil {
			return err
		}
		dark, err := WindowsIcon(s, true)
		if err != nil {
			return err
		}
		t.raw.SetIcon(light)
		t.raw.SetDarkModeIcon(dark)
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
