// Package tray 构建并管理托盘常驻图标与菜单。
//
// 本包分两层：
//   - menu.go：纯数据的菜单模型与 BuildMenu（不依赖 Wails，可直接单测）
//   - tray.go：把菜单模型交给 Wails 的 SystemTray，并处理四态图标切换
//
// 菜单里不放任何设备/网络逻辑：设备列表、共享目录、在线数都由调用方通过
// Model 传进来；「打开设置窗口」「退出」等动作也走注入的回调，包内不取全局单例。
package tray

import "fmt"

// Item 是菜单里的一项（纯数据）。
//
// IsStatus 表示不可点的状态行，IsSeparator 表示分隔线；
// HasSubmenu 让空子菜单也画出「▸」（0 台设备时仍显示箭头，只是置灰）。
type Item struct {
	Label       string
	Enabled     bool
	Children    []Item
	HasSubmenu  bool
	IsSeparator bool
	IsStatus    bool
	Action      func()
}

// Device 是设备列表里的一台设备。Displays 非空时「截取对方屏幕」里该设备
// 展开成二级子菜单（每台显示器一项，ID 用于发起截屏，Label 显示名字+分辨率）。
type Device struct {
	Name     string
	Displays []Display
}

// Display 对方设备的一台显示器（托盘菜单里的一项）。
type Display struct {
	ID    string
	Label string
}

// Model 是构建菜单所需的全部输入。
type Model struct {
	// OnlineCount 在线设备数（本轮恒为 0）。
	OnlineCount int
	// Devices 已配对设备；为空时三个设备子菜单置灰。
	Devices []Device
	// SharedDirs 本机共享目录；为空时「共享目录」「在访达中打开共享目录」置灰。
	SharedDirs []string
	// ClipboardEnabled 剪贴板窗口是否可用；未配置时「查看共享剪贴板内容」置灰。
	ClipboardEnabled bool

	OnOpenSettings  func()
	OnOpenSharedDir func(dir string)
	OnControlDevice func(device string)
	OnCaptureScreen func(device string)
	// OnCaptureDisplay 选中某台设备的某块显示器时触发（二级菜单）。
	OnCaptureDisplay func(device string, displayID string)
	OnSendFiles      func(device string)
	OnViewClipboard  func()
	OnQuit           func()
}

// 菜单文案，按原型托盘菜单逐字照抄。
const (
	StatusFormat       = "LanLink · 在线 · %d 台设备"
	LabelControl       = "键盘鼠标控制"
	LabelCapture       = "截取对方屏幕"
	LabelSendFiles     = "发送文件…"
	LabelSharedDirs    = "共享目录"
	LabelOpenSharedDir = "在访达中打开共享目录"
	LabelOpenSettings  = "打开设置…"
	LabelViewClipboard = "查看共享剪贴板内容"
	LabelQuit          = "退出 LanLink"
)

// BuildMenu 把模型转成菜单项列表（纯函数，不依赖 Wails）。
//
// 顺序与原型一致：
//
//	状态行 / 分隔线 / 键盘鼠标控制 ▸ / 截取对方屏幕 ▸ / 发送文件… ▸ /
//	共享目录 ▸ / 在访达中打开共享目录 / 分隔线 / 打开设置… /
//	查看共享剪贴板内容 / 分隔线 / 退出 LanLink
func BuildMenu(m Model) []Item {
	hasDevices := len(m.Devices) > 0
	hasDirs := len(m.SharedDirs) > 0

	return []Item{
		{
			Label:    fmt.Sprintf(StatusFormat, m.OnlineCount),
			Enabled:  false,
			IsStatus: true,
		},
		{IsSeparator: true},
		{
			Label:      LabelControl,
			Enabled:    hasDevices,
			HasSubmenu: true,
			Children:   deviceItems(m.Devices, m.OnControlDevice),
		},
		{
			Label:      LabelCapture,
			Enabled:    hasDevices,
			HasSubmenu: true,
			Children:   captureItems(m.Devices, m.OnCaptureScreen, m.OnCaptureDisplay),
		},
		{
			Label:      LabelSendFiles,
			Enabled:    hasDevices,
			HasSubmenu: true,
			Children:   deviceItems(m.Devices, m.OnSendFiles),
		},
		{
			Label:      LabelSharedDirs,
			Enabled:    hasDirs,
			HasSubmenu: true,
			Children:   sharedDirItems(m.SharedDirs, m.OnOpenSharedDir),
		},
		{
			Label:   LabelOpenSharedDir,
			Enabled: hasDirs && m.OnOpenSharedDir != nil,
			Action: func() {
				if m.OnOpenSharedDir != nil && len(m.SharedDirs) > 0 {
					m.OnOpenSharedDir(m.SharedDirs[0])
				}
			},
		},
		{IsSeparator: true},
		{
			Label:   LabelOpenSettings,
			Enabled: m.OnOpenSettings != nil,
			Action:  m.OnOpenSettings,
		},
		{
			Label:   LabelViewClipboard,
			Enabled: m.ClipboardEnabled && m.OnViewClipboard != nil,
			Action:  m.OnViewClipboard,
		},
		{IsSeparator: true},
		{
			Label:   LabelQuit,
			Enabled: m.OnQuit != nil,
			Action:  m.OnQuit,
		},
	}
}

// deviceItems 生成设备子菜单：每台设备一项，点它触发 cb(name)。
func deviceItems(devices []Device, cb func(string)) []Item {
	if len(devices) == 0 {
		return nil
	}
	out := make([]Item, 0, len(devices))
	for _, d := range devices {
		name := d.Name
		item := Item{Label: name, Enabled: true}
		if cb != nil {
			item.Action = func() { cb(name) }
		}
		out = append(out, item)
	}
	return out
}

// captureItems 生成「截取对方屏幕」子菜单：每台设备一项；该设备已有显示器
// 列表时，设备项自身带二级子菜单（每台显示器一项），点显示器直接发起截屏。
// 没有显示器列表时退回「点设备触发 cbDevice（去取列表 / 单显示器直接截）」。
func captureItems(devices []Device, cbDevice func(string), cbDisplay func(string, string)) []Item {
	if len(devices) == 0 {
		return nil
	}
	out := make([]Item, 0, len(devices))
	for _, d := range devices {
		name := d.Name
		if len(d.Displays) == 0 {
			item := Item{Label: name, Enabled: true}
			if cbDevice != nil {
				item.Action = func() { cbDevice(name) }
			}
			out = append(out, item)
			continue
		}
		sub := make([]Item, 0, len(d.Displays))
		for _, dp := range d.Displays {
			disp := dp
			label := disp.Label
			if label == "" {
				label = disp.ID
			}
			it := Item{Label: label, Enabled: true}
			if cbDisplay != nil {
				it.Action = func() { cbDisplay(name, disp.ID) }
			}
			sub = append(sub, it)
		}
		out = append(out, Item{Label: name, Enabled: true, HasSubmenu: true, Children: sub})
	}
	return out
}

// sharedDirItems 生成共享目录子菜单：每个目录一项。
func sharedDirItems(dirs []string, cb func(string)) []Item {
	if len(dirs) == 0 {
		return nil
	}
	out := make([]Item, 0, len(dirs))
	for _, d := range dirs {
		dir := d
		item := Item{Label: dir, Enabled: true}
		if cb != nil {
			item.Action = func() { cb(dir) }
		}
		out = append(out, item)
	}
	return out
}
