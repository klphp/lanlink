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
	// Radio 表示这一项是单选组里的一员（「键盘鼠标控制」的四种模式），
	// Checked 标出当前生效的那个 —— 交给 Wails 的 AddRadio 渲染。
	Radio   bool
	Checked bool
	Action  func()
}

// Device 是设备列表里的一台设备。Online 为 false 时菜单里标注「（离线）」；
// Displays 非空时「屏幕截图」里该设备展开成二级子菜单（每台显示器一项，
// ID 用于发起截屏，Label 显示名字+分辨率）。
type Device struct {
	// ID 是设备 ID（peers.json 的主键）。菜单里的回调一律传 ID、不传 Name：
	// 已配对设备改名后按名字反查会查不到，点击就成了「没反应 / 像离线」。
	ID       string
	Name     string
	Online   bool
	Displays []Display
}

// Display 对方设备的一台显示器（托盘菜单里的一项）。
type Display struct {
	ID    string
	Label string
}

// RemoteSharedEntry 对方设备开放的一个共享目录（托盘「共享目录」三级菜单里的一项）。
//
// Access 取 internal/shared 的权限档位原值（ro / rw / modify）；菜单里括注成
// 「只读 / 读写 / 全部」，与界面词条同口径。
type RemoteSharedEntry struct {
	Path   string
	Access string
}

// labelRemoteSharedEmpty 设备在线但没有共享任何目录时，子菜单里那一项不可点的占位。
const labelRemoteSharedEmpty = "（未共享目录）"

// labelRemoteSharedPending 在线设备还没把目录列表拉回来时，子菜单里那一项不可点的占位。
const labelRemoteSharedPending = "（正在读取…）"

// remoteSharedAccessLabel 权限档位的中文括注（同界面 settings.shared.access.*）。
func remoteSharedAccessLabel(access string) string {
	switch access {
	case "ro":
		return "只读"
	case "rw":
		return "读写"
	case "modify":
		return "全部"
	default:
		return access
	}
}

// remoteSharedDirLabel 目录项标签：目录路径 + 权限档位括注（如「D:\Files（读写）」）。
func remoteSharedDirLabel(e RemoteSharedEntry) string {
	if a := remoteSharedAccessLabel(e.Access); a != "" {
		return e.Path + "（" + a + "）"
	}
	return e.Path
}

// 键鼠控制的四种模式（菜单文案，单选一组：键盘控制 / 鼠标控制 / 键鼠控制 / 关闭）。
const (
	ControlModeKeyboard = "键盘控制"
	ControlModeMouse    = "鼠标控制"
	ControlModeBoth     = "键鼠控制"
	ControlModeOff      = "关闭"
)

// ControlModes 是「键盘鼠标控制」子菜单里的四模式，顺序固定（连续、不带分隔线）。
var ControlModes = []string{ControlModeKeyboard, ControlModeMouse, ControlModeBoth, ControlModeOff}

// deviceLabel 设备在菜单里的显示名；离线时括注（离线）。回调传设备 ID，不传显示名。
func deviceLabel(d Device) string {
	if d.Online {
		return d.Name
	}
	return d.Name + "（离线）"
}

// Model 是构建菜单所需的全部输入。
type Model struct {
	// OnlineCount 在线设备数。
	OnlineCount int
	// Devices 已配对设备；为空时三个设备子菜单置灰。
	Devices []Device
	// RemoteShared 设备 ID → 该设备开放出来的共享目录列表（托盘「共享目录」
	// 三级菜单的第三层数据，由调用方异步拉好后填进来；未拉到的设备不在表里）。
	RemoteShared map[string][]RemoteSharedEntry
	// SharedDirs 本机共享目录；为空时「我的共享目录」置灰。
	SharedDirs []string
	// ScreenshotDir 截图保存目录（绝对路径）；为空时「打开截图保存目录」置灰。
	ScreenshotDir string
	// ClipboardEnabled 剪贴板窗口是否可用；未配置时「查看共享剪贴板内容」置灰。
	ClipboardEnabled bool
	// ControlModes 设备名 → 当前键鼠控制模式（只用于菜单打勾，其它包不解释它）。
	ControlModes map[string]string
	// ControlError 最近一次键鼠控制没起来的原因（空 = 没有失败）。
	// 非空时在菜单顶部多出一行不可点的原因行，用户看得见失败而不是只有日志。
	ControlError string

	OnOpenSettings func()
	// 下面的设备回调一律传设备 ID（不是显示名）：已配对设备改名后按名字反查会
	// 查不到，点击就成了「没反应、像离线」。
	// OnRemoteSettings 选中「远程设置」子菜单里的某台设备时触发（传设备 ID）。
	OnRemoteSettings func(device string)
	// OnOpenRemoteShared 选中对方组「共享目录」三级菜单里的某个目录项时触发
	// （传设备 ID 与目录路径）；设备项本身只是展开子菜单，不带动作。
	OnOpenRemoteSharedDir func(device, dir string)
	OnOpenSharedDir       func(dir string)
	// OnControlDevice 选中某台设备 + 某种模式时触发（传设备 ID，模式取 ControlMode* 之一）。
	OnControlDevice func(device string, mode string)
	OnCaptureScreen func(device string)
	// OnCaptureDisplay 选中某台设备的某块显示器时触发（二级菜单，传设备 ID 与显示器 ID）。
	OnCaptureDisplay func(device string, displayID string)
	OnSendFiles      func(device string) // 参数是设备 ID
	OnViewClipboard  func()
	// OnOpenScreenshotDir 打开截图保存目录（绝对路径，由调用方把 settings 值展开）。
	OnOpenScreenshotDir func(dir string)
	OnQuit              func()
}

// 菜单文案，按原型托盘菜单逐字照抄。
const (
	StatusFormat = "LanLink · 在线 · %d 台设备"
	// ControlErrorFormat 键鼠控制没起来时，状态行下面那行原因的前缀。
	ControlErrorFormat = "键盘鼠标控制未开始："
	LabelControl       = "键盘鼠标控制"
	LabelCapture       = "屏幕截图"
	LabelSendFiles     = "发送文件…"
	// LabelSharedDirs 是己方组的「我的共享目录」；LabelRemoteSharedDirs 是对方组的
	// 「共享目录」——先列主机列表，选中某台设备再去对方共享目录面板（另开卡接）。
	LabelSharedDirs        = "我的共享目录"
	LabelRemoteSharedDirs  = "共享目录"
	LabelOpenScreenshotDir = "打开截图保存目录"
	LabelOpenSettings      = "设置选项"
	LabelRemoteSettings    = "远程设置"
	LabelViewClipboard     = "查看剪贴板内容"
	LabelQuit              = "退出 LanLink"
)

// BuildMenu 把模型转成菜单项列表（纯函数，不依赖 Wails）。
//
// 顺序（按「对方」/「己方」两组，组间用分隔线隔开）：
//
//	状态行（+ 键鼠控制失败原因行） / 分隔线 /
//	键盘鼠标控制 ▸ / 屏幕截图 ▸ / 发送文件… ▸ / 共享目录 ▸ / 远程设置 ▸ /
//	分隔线 / 我的共享目录 ▸ / 打开截图保存目录 / 查看剪贴板内容 / 设置选项 /
//	分隔线 / 退出 LanLink
//
// 对方组的「共享目录」子菜单是主机列表（选设备），再进对方的共享目录面板
// （远端「主机列表 → 对方共享目录」另开卡接）。
func BuildMenu(m Model) []Item {
	hasDevices := len(m.Devices) > 0
	hasDirs := len(m.SharedDirs) > 0

	items := []Item{
		{
			Label:    fmt.Sprintf(StatusFormat, m.OnlineCount),
			Enabled:  false,
			IsStatus: true,
		},
	}
	// 键鼠控制没起来时多一行原因（用户看得见，不只剩日志）。平时不出现，
	// 菜单项顺序与原型逐项对齐不受影响。
	if m.ControlError != "" {
		items = append(items, Item{
			Label:    ControlErrorFormat + m.ControlError,
			Enabled:  false,
			IsStatus: true,
		})
	}
	return append(items, []Item{
		Item{IsSeparator: true},
		// ── 对方组 ──
		{
			Label:      LabelControl,
			Enabled:    hasDevices,
			HasSubmenu: true,
			Children:   controlItems(m.Devices, m.OnControlDevice, m.ControlModes),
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
			Label:      LabelRemoteSharedDirs,
			Enabled:    hasDevices,
			HasSubmenu: true,
			Children:   remoteSharedItems(m.Devices, m.RemoteShared, m.OnOpenRemoteSharedDir),
		},
		{
			Label:      LabelRemoteSettings,
			Enabled:    hasDevices,
			HasSubmenu: true,
			Children:   remoteSettingsItems(m.Devices, m.OnRemoteSettings),
		},
		{IsSeparator: true},
		// ── 己方组 ──
		{
			Label:      LabelSharedDirs,
			Enabled:    hasDirs,
			HasSubmenu: true,
			Children:   sharedDirItems(m.SharedDirs, m.OnOpenSharedDir),
		},
		{
			Label:   LabelOpenScreenshotDir,
			Enabled: m.ScreenshotDir != "" && m.OnOpenScreenshotDir != nil,
			Action: func() {
				if m.OnOpenScreenshotDir != nil && m.ScreenshotDir != "" {
					m.OnOpenScreenshotDir(m.ScreenshotDir)
				}
			},
		},
		{
			Label:   LabelViewClipboard,
			Enabled: m.ClipboardEnabled && m.OnViewClipboard != nil,
			Action:  m.OnViewClipboard,
		},
		{
			Label:   LabelOpenSettings,
			Enabled: m.OnOpenSettings != nil,
			Action:  m.OnOpenSettings,
		},
		{IsSeparator: true},
		{
			Label:   LabelQuit,
			Enabled: m.OnQuit != nil,
			Action:  m.OnQuit,
		},
	}...)
}

// deviceItems 生成设备子菜单：每台设备一项（离线时标注），点它触发 cb(id)。
func deviceItems(devices []Device, cb func(string)) []Item {
	if len(devices) == 0 {
		return nil
	}
	out := make([]Item, 0, len(devices))
	for _, d := range devices {
		id := d.ID
		label := deviceLabel(d)
		item := Item{Label: label, Enabled: true}
		if cb != nil {
			item.Action = func() { cb(id) }
		}
		out = append(out, item)
	}
	return out
}

// remoteSettingsItems 生成「远程设置」子菜单：每台已配对设备一项，
// 离线设备也列出但置灰（deviceLabel 已括注「（离线）」）。
func remoteSettingsItems(devices []Device, cb func(string)) []Item {
	if len(devices) == 0 {
		return nil
	}
	out := make([]Item, 0, len(devices))
	for _, d := range devices {
		id := d.ID
		item := Item{Label: deviceLabel(d), Enabled: d.Online}
		if cb != nil && d.Online {
			item.Action = func() { cb(id) }
		}
		out = append(out, item)
	}
	return out
}

// controlItems 生成「键盘鼠标控制」子菜单：每台设备一项，设备项自身带二级子菜单
// （四种模式一组，当前模式打勾）。点模式触发 cb(deviceID, mode)。
func controlItems(devices []Device, cb func(device, mode string), active map[string]string) []Item {
	if len(devices) == 0 {
		return nil
	}
	out := make([]Item, 0, len(devices))
	for _, d := range devices {
		id := d.ID
		cur := active[id]
		sub := make([]Item, 0, len(ControlModes))
		for _, mode := range ControlModes {
			md := mode
			it := Item{Label: md, Enabled: true, Radio: true, Checked: cur == md}
			if cb != nil {
				it.Action = func() { cb(id, md) }
			}
			sub = append(sub, it)
		}
		out = append(out, Item{Label: deviceLabel(d), Enabled: true, HasSubmenu: true, Children: sub})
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
		id := d.ID
		if len(d.Displays) == 0 {
			item := Item{Label: deviceLabel(d), Enabled: true}
			if cbDevice != nil {
				item.Action = func() { cbDevice(id) }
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
				it.Action = func() { cbDisplay(id, disp.ID) }
			}
			sub = append(sub, it)
		}
		out = append(out, Item{Label: deviceLabel(d), Enabled: true, HasSubmenu: true, Children: sub})
	}
	return out
}

// remoteSharedItems 生成对方组「共享目录」的三级子菜单。
//
// 三级：共享目录 ▸ 设备（每台已配对设备一项）▸ 该设备的共享目录列表。
//   - 在线设备：HasSubmenu=true，Children 是这台设备的共享目录（标签为目录路径 +
//     权限括注，点一项回调 cb(设备ID, 目录路径)）；
//   - 设备的目录列表为空（拉到了但没共享任何目录）：子菜单里一项不可点的
//     「（未共享目录）」；还没拉到（RemoteShared 里没有这台）时一项不可点的
//     「（正在读取…）」，不当成「没有共享目录」；
//   - 离线设备：置灰、不给子菜单（deviceLabel 已括注「（离线）」）；
//   - 0 台设备：返回 nil，外层「共享目录」整项由 BuildMenu 置灰。
func remoteSharedItems(devices []Device, cache map[string][]RemoteSharedEntry, cb func(device, dir string)) []Item {
	if len(devices) == 0 {
		return nil
	}
	out := make([]Item, 0, len(devices))
	for _, d := range devices {
		id := d.ID
		if !d.Online {
			out = append(out, Item{Label: deviceLabel(d), Enabled: false})
			continue
		}
		ents, known := cache[id]
		sub := make([]Item, 0, len(ents))
		if !known {
			sub = append(sub, Item{Label: labelRemoteSharedPending, Enabled: false})
		} else if len(ents) == 0 {
			sub = append(sub, Item{Label: labelRemoteSharedEmpty, Enabled: false})
		} else {
			for _, e := range ents {
				ent := e
				it := Item{Label: remoteSharedDirLabel(ent), Enabled: true}
				if cb != nil {
					it.Action = func() { cb(id, ent.Path) }
				}
				sub = append(sub, it)
			}
		}
		out = append(out, Item{Label: deviceLabel(d), Enabled: true, HasSubmenu: true, Children: sub})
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
