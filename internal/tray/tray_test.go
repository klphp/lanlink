package tray

import (
	"strings"
	"testing"
)

// 菜单模型是纯函数，直接按原型逐项断言：顺序、文案、置灰条件。
func labels(items []Item) []string {
	out := make([]string, 0, len(items))
	for _, it := range items {
		switch {
		case it.IsSeparator:
			out = append(out, "---")
		default:
			out = append(out, it.Label)
		}
	}
	return out
}

func findItem(items []Item, label string) (Item, bool) {
	for _, it := range items {
		if it.Label == label {
			return it, true
		}
	}
	return Item{}, false
}

func TestBuildMenuOrderAndLabels(t *testing.T) {
	got := labels(BuildMenu(Model{OnlineCount: 0}))
	want := []string{
		"LanLink · 在线 · 0 台设备",
		"---",
		// 对方组
		"键盘鼠标控制",
		"屏幕截图",
		"发送文件…",
		"共享目录",
		"远程设置",
		"---",
		// 己方组
		"我的共享目录",
		"打开截图保存目录",
		"查看剪贴板内容",
		"设置选项",
		"---",
		"退出 LanLink",
	}
	if len(got) != len(want) {
		t.Fatalf("菜单项数 %d，期望 %d：%v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("第 %d 项 = %q，期望 %q", i, got[i], want[i])
		}
	}
}

// 菜单结构逐项断言：分组分隔线、每项是否有子菜单、Enabled 口径。
// 对方组：键盘鼠标控制 ▸ / 屏幕截图 ▸ / 发送文件… ▸ / 共享目录 ▸ / 远程设置 ▸
// 己方组：我的共享目录 ▸ / 打开截图保存目录 / 查看剪贴板内容 / 设置选项
func TestBuildMenuGroupsAndStructure(t *testing.T) {
	m := BuildMenu(Model{
		OnlineCount:         1,
		Devices:             []Device{{ID: "id-mbp", Name: "MacBook-Pro", Online: true}},
		SharedDirs:          []string{"/tmp/demo"},
		ScreenshotDir:       "/tmp/shot",
		ClipboardEnabled:    true,
		OnOpenSettings:      func() {},
		OnViewClipboard:     func() {},
		OnOpenScreenshotDir: func(string) {},
		OnQuit:              func() {},
	})
	type row struct {
		label   string
		sub     bool
		enabled bool
	}
	want := []row{
		{"LanLink · 在线 · 1 台设备", false, false},
		{"---", false, false},
		{"键盘鼠标控制", true, true},
		{"屏幕截图", true, true},
		{"发送文件…", true, true},
		{"共享目录", true, true},
		{"远程设置", true, true},
		{"---", false, false},
		{"我的共享目录", true, true},
		{"打开截图保存目录", false, true},
		{"查看剪贴板内容", false, true},
		{"设置选项", false, true},
		{"---", false, false},
		{"退出 LanLink", false, true},
	}
	if len(m) != len(want) {
		t.Fatalf("菜单项数 %d，期望 %d", len(m), len(want))
	}
	for i, w := range want {
		it := m[i]
		if w.label == "---" {
			if !it.IsSeparator {
				t.Errorf("第 %d 项应是分隔线，得到 %+v", i, it)
			}
			continue
		}
		if it.IsSeparator {
			t.Errorf("第 %d 项 %q 不应是分隔线", i, w.label)
			continue
		}
		if it.Label != w.label {
			t.Errorf("第 %d 项 = %q，期望 %q", i, it.Label, w.label)
		}
		if it.HasSubmenu != w.sub {
			t.Errorf("%q 的 HasSubmenu = %v，期望 %v", w.label, it.HasSubmenu, w.sub)
		}
		if it.Enabled != w.enabled {
			t.Errorf("%q 的 Enabled = %v，期望 %v", w.label, it.Enabled, w.enabled)
		}
	}
}

func TestBuildMenuStatusLineFollowsCount(t *testing.T) {
	cases := []struct {
		name string
		n    int
		want string
	}{
		{"0 台", 0, "LanLink · 在线 · 0 台设备"},
		{"1 台", 1, "LanLink · 在线 · 1 台设备"},
		{"3 台", 3, "LanLink · 在线 · 3 台设备"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := BuildMenu(Model{OnlineCount: c.n})
			if len(m) == 0 || !m[0].IsStatus {
				t.Fatal("第一项应是状态行")
			}
			if m[0].Label != c.want {
				t.Errorf("状态行 = %q，期望 %q", m[0].Label, c.want)
			}
			if m[0].Enabled {
				t.Error("状态行不应可点")
			}
		})
	}
}

func TestBuildMenuNoDevicesDisablesDeviceItems(t *testing.T) {
	m := BuildMenu(Model{OnlineCount: 0, ClipboardEnabled: false, OnOpenSettings: func() {}})
	for _, label := range []string{LabelControl, LabelCapture, LabelSendFiles, LabelRemoteSharedDirs} {
		it, ok := findItem(m, label)
		if !ok {
			t.Fatalf("缺少菜单项 %q", label)
		}
		if it.Enabled {
			t.Errorf("0 台设备时 %q 应置灰", label)
		}
		if len(it.Children) != 0 {
			t.Errorf("0 台设备时 %q 子菜单应为空", label)
		}
	}
	// 本机相关的项照常可点（打开设置；共享目录为空时置灰）
	it, _ := findItem(m, LabelOpenSettings)
	if !it.Enabled {
		t.Error("打开设置… 应可点")
	}
	dir, _ := findItem(m, LabelSharedDirs)
	if dir.Enabled {
		t.Error("0 条共享目录时 我的共享目录 应置灰")
	}
	if _, ok := findItem(m, "在访达中打开共享目录"); ok {
		t.Error("「在访达中打开共享目录」应已删除")
	}
	shot, _ := findItem(m, LabelOpenScreenshotDir)
	if shot.Enabled {
		t.Error("未给截图目录时 打开截图保存目录 应置灰")
	}
	cb, _ := findItem(m, LabelViewClipboard)
	if cb.Enabled {
		t.Error("剪贴板未配置时 查看共享剪贴板内容 应置灰")
	}
}

func TestBuildMenuWithDeviceEnablesAndListsName(t *testing.T) {
	m := BuildMenu(Model{
		OnlineCount:     1,
		Devices:         []Device{{ID: "id-mbp", Name: "MacBook-Pro", Online: true}},
		OnControlDevice: func(string, string) {},
		OnCaptureScreen: func(string) {},
		OnSendFiles:     func(string) {},
	})
	for _, label := range []string{LabelControl, LabelCapture, LabelSendFiles} {
		it, ok := findItem(m, label)
		if !ok {
			t.Fatalf("缺少菜单项 %q", label)
		}
		if !it.Enabled {
			t.Errorf("有设备时 %q 应可点", label)
		}
		if len(it.Children) != 1 || it.Children[0].Label != "MacBook-Pro" {
			t.Errorf("%q 子菜单 = %v，期望含 MacBook-Pro", label, labels(it.Children))
		}
	}
}

func TestBuildMenuSharedDirs(t *testing.T) {
	var opened string
	m := BuildMenu(Model{
		SharedDirs:      []string{"~/Work/lanlink-demo", "~/Pictures/screenshots"},
		OnOpenSharedDir: func(d string) { opened = d },
	})
	if LabelSharedDirs != "我的共享目录" {
		t.Errorf("共享目录菜单标题 = %q，期望 我的共享目录", LabelSharedDirs)
	}
	it, _ := findItem(m, LabelSharedDirs)
	if !it.Enabled {
		t.Error("有共享目录时 我的共享目录 应可点")
	}
	if len(it.Children) != 2 {
		t.Fatalf("共享目录子菜单应 2 项，得到 %d", len(it.Children))
	}
	it.Children[0].Action()
	if opened != "~/Work/lanlink-demo" {
		t.Errorf("点第一项应回传第一个目录，得到 %q", opened)
	}
	if _, ok := findItem(m, "在访达中打开共享目录"); ok {
		t.Error("「在访达中打开共享目录」应已删除，只保留 我的共享目录 二级菜单")
	}
}

// 托盘「打开截图保存目录」：有目录且给了回调才可点，点它回传该目录。
func TestBuildMenuOpenScreenshotDir(t *testing.T) {
	var got string
	m := BuildMenu(Model{
		ScreenshotDir:       "/Users/alice/Pictures/lanlink/screenshots",
		OnOpenScreenshotDir: func(d string) { got = d },
	})
	it, ok := findItem(m, LabelOpenScreenshotDir)
	if !ok {
		t.Fatalf("缺少菜单项 %q", LabelOpenScreenshotDir)
	}
	if !it.Enabled {
		t.Error("有截图目录时 打开截图保存目录 应可点")
	}
	it.Action()
	if got != "/Users/alice/Pictures/lanlink/screenshots" {
		t.Errorf("点它应回传截图目录，得到 %q", got)
	}
	// 没给目录（或没给回调）时置灰
	m2 := BuildMenu(Model{OnOpenScreenshotDir: func(string) {}})
	if it2, _ := findItem(m2, LabelOpenScreenshotDir); it2.Enabled {
		t.Error("目录为空时 打开截图保存目录 应置灰")
	}
}

func TestBuildMenuActionsFire(t *testing.T) {
	var got []string
	m := BuildMenu(Model{
		OnOpenSettings: func() { got = append(got, "settings") },
		OnQuit:         func() { got = append(got, "quit") },
	})
	it, _ := findItem(m, LabelOpenSettings)
	if !it.Enabled || it.Action == nil {
		t.Fatal("打开设置… 应有动作")
	}
	it.Action()
	q, _ := findItem(m, LabelQuit)
	q.Action()
	if strings.Join(got, ",") != "settings,quit" {
		t.Errorf("回调顺序 = %v", got)
	}
}

// 四态图标：每个状态都要能取到非空 PNG 字节（嵌入的图标文件没漏）。
func TestIconBytesForAllStates(t *testing.T) {
	states := []State{StateIdle, StateOnline, StateMirroring, StateCaptured}
	for _, s := range states {
		b, err := IconBytes(s)
		if err != nil {
			t.Errorf("%s: %v", s, err)
			continue
		}
		if len(b) == 0 {
			t.Errorf("%s: 图标字节为空", s)
		}
		// PNG 魔数，防止嵌到空文件或错文件
		if len(b) < 8 || string(b[:8]) != "\x89PNG\r\n\x1a\n" {
			t.Errorf("%s: 不是 PNG（前 8 字节 %q）", s, b[:min(8, len(b))])
		}
		if State(s).Tooltip() == "" {
			t.Errorf("%s: tooltip 为空", s)
		}
	}
}

func TestIconBytesUnknownStateErrors(t *testing.T) {
	if _, err := IconBytes(State("nope")); err == nil {
		t.Error("未知状态应报错，而不是返回空图标")
	}
}

func TestBuildMenuCaptureDisplaysTwoLevel(t *testing.T) {
	var gotDevice, gotDisplay string
	m := BuildMenu(Model{
		Devices: []Device{
			{ID: "id-mac-b", Name: "Mac-B", Displays: []Display{{ID: "69734406", Label: "DELL U2720Q（主屏） 3840x2400"}, {ID: "2", Label: "内建显示器 1440x900"}}},
			{ID: "id-mac-c", Name: "Mac-C"},
		},
		OnCaptureScreen:  func(d string) { gotDevice = d },
		OnCaptureDisplay: func(d, id string) { gotDevice, gotDisplay = d, id },
	})
	it, ok := findItem(m, LabelCapture)
	if !ok || !it.Enabled {
		t.Fatalf("截取对方屏幕应可点")
	}
	if len(it.Children) != 2 {
		t.Fatalf("应有 2 台设备，得到 %d", len(it.Children))
	}
	if len(it.Children[0].Children) != 2 {
		t.Fatalf("有显示器的设备应展开二级子菜单 2 项，得到 %d", len(it.Children[0].Children))
	}
	it.Children[0].Children[1].Action()
	if gotDevice != "id-mac-b" || gotDisplay != "2" {
		t.Errorf("点显示器应回传设备 ID 与显示器 ID，得到 %q %q", gotDevice, gotDisplay)
	}
	if len(it.Children[1].Children) != 0 {
		t.Fatalf("没有显示器列表的设备不应有二级子菜单")
	}
	gotDevice, gotDisplay = "", ""
	it.Children[1].Action()
	if gotDevice != "id-mac-c" || gotDisplay != "" {
		t.Errorf("无显示器列表时应回退到设备级回调，得到 %q %q", gotDevice, gotDisplay)
	}
}

func TestBuildMenuCaptureDisplaysEmptyDisabled(t *testing.T) {
	m := BuildMenu(Model{})
	it, ok := findItem(m, LabelCapture)
	if !ok {
		t.Fatal("缺少截取对方屏幕")
	}
	if it.Enabled {
		t.Error("0 台设备时截取对方屏幕应置灰")
	}
}

// 「键盘鼠标控制」是两级：设备 → 四种模式（键盘控制/鼠标控制/键鼠控制/关闭），
// 当前模式打勾；点模式回传设备 ID 与模式名（按 ID 不按名字，改名不脱钩）。离线设备在标签里括注（离线）。
func TestBuildMenuControlTwoLevel(t *testing.T) {
	var gotDevice, gotMode string
	m := BuildMenu(Model{
		Devices: []Device{
			{ID: "id-mac-b", Name: "Mac-B", Online: true},
			{ID: "id-imac", Name: "iMac", Online: false},
		},
		ControlModes:    map[string]string{"id-mac-b": ControlModeBoth},
		OnControlDevice: func(d, mode string) { gotDevice, gotMode = d, mode },
	})
	it, ok := findItem(m, LabelControl)
	if !ok || !it.Enabled {
		t.Fatal("键盘鼠标控制应可点")
	}
	if len(it.Children) != 2 {
		t.Fatalf("应有 2 台设备，得到 %d", len(it.Children))
	}
	if it.Children[0].Label != "Mac-B" {
		t.Errorf("在线设备标签 = %q，不应带括注", it.Children[0].Label)
	}
	if it.Children[1].Label != "iMac（离线）" {
		t.Errorf("离线设备标签 = %q，应括注（离线）", it.Children[1].Label)
	}
	modes := it.Children[0].Children
	if len(modes) != 4 {
		t.Fatalf("模式应有 4 项，得到 %d", len(modes))
	}
	wantLabels := []string{ControlModeKeyboard, ControlModeMouse, ControlModeBoth, ControlModeOff}
	for i, w := range wantLabels {
		if modes[i].Label != w {
			t.Errorf("第 %d 个模式 = %q，期望 %q", i, modes[i].Label, w)
		}
		if !modes[i].Radio {
			t.Errorf("模式 %q 应是单选项", w)
		}
	}
	if !modes[2].Checked || modes[0].Checked {
		t.Errorf("当前模式应只有 %q 打勾", ControlModeBoth)
	}
	modes[0].Action()
	if gotDevice != "id-mac-b" || gotMode != ControlModeKeyboard {
		t.Errorf("点模式应回传设备与模式，得到 %q %q", gotDevice, gotMode)
	}
	// 离线设备点模式也传 ID（标签带（离线），回传值不带）。
	it.Children[1].Children[3].Action()
	if gotDevice != "id-imac" || gotMode != ControlModeOff {
		t.Errorf("离线设备回传 = %q %q，期望 id-imac / 关闭", gotDevice, gotMode)
	}
}

// 没在跑控制时没有任何模式打勾。
func TestBuildMenuControlNoActiveMode(t *testing.T) {
	m := BuildMenu(Model{Devices: []Device{{Name: "Mac-B", Online: true}}})
	it, _ := findItem(m, LabelControl)
	for _, md := range it.Children[0].Children {
		if md.Checked {
			t.Errorf("没有在跑控制时 %q 不应打勾", md.Label)
		}
	}
}

// 远程设置子菜单：列已配对设备（离线也列但置灰），点在线设备回调传设备 ID（按 ID 命中设备，不按名字）。
func TestBuildMenuRemoteSettings(t *testing.T) {
	// 无设备：子菜单存在但置灰、无子项
	m0 := BuildMenu(Model{})
	it0, ok := findItem(m0, LabelRemoteSettings)
	if !ok {
		t.Fatalf("缺少菜单项 %q", LabelRemoteSettings)
	}
	if it0.Enabled {
		t.Error("没有已配对设备时 远程设置 应置灰")
	}
	if len(it0.Children) != 0 {
		t.Errorf("没有设备时子项应为空，得到 %d 项", len(it0.Children))
	}

	// 有设备：在线可点、离线置灰且括注（离线）
	var got []string
	m := BuildMenu(Model{
		Devices: []Device{
			{ID: "id-bed-mac", Name: "卧室-Mac", Online: true},
			{ID: "id-study-pc", Name: "书房-PC", Online: false},
		},
		OnRemoteSettings: func(device string) { got = append(got, device) },
	})
	it, ok := findItem(m, LabelRemoteSettings)
	if !ok {
		t.Fatalf("缺少菜单项 %q", LabelRemoteSettings)
	}
	if !it.Enabled {
		t.Error("有设备时 远程设置 应可点")
	}
	if len(it.Children) != 2 {
		t.Fatalf("子项应有 2 台设备，得到 %d", len(it.Children))
	}
	if it.Children[0].Label != "卧室-Mac" || !it.Children[0].Enabled {
		t.Errorf("在线设备项不对：%+v", it.Children[0])
	}
	if it.Children[1].Label != "书房-PC（离线）" || it.Children[1].Enabled {
		t.Errorf("离线设备项应括注离线且置灰：%+v", it.Children[1])
	}
	it.Children[0].Action()
	if len(got) != 1 || got[0] != "id-bed-mac" {
		t.Errorf("点在线设备应回调设备 ID（不带（离线）），得到 %v", got)
	}
	if it.Children[1].Action != nil {
		t.Error("离线设备项不该有动作")
	}
}

// 对方组「共享目录」是三级菜单：共享目录 ▸ 设备 ▸ 该设备的共享目录列表。
// 无设备置灰空子项；离线设备置灰、不给子菜单；在线设备带目录子菜单（标签是目录
// 路径 + 权限括注），点目录项回调 (设备ID, 目录路径)；在线但没共享目录显示
// 不可点的「（未共享目录）」，还没拉到显示「（正在读取…）」。
func TestBuildMenuRemoteSharedDirsHostList(t *testing.T) {
	// 无设备：置灰、子项为空
	m0 := BuildMenu(Model{SharedDirs: []string{"/tmp/demo"}})
	it0, ok := findItem(m0, LabelRemoteSharedDirs)
	if !ok {
		t.Fatalf("缺少菜单项 %q", LabelRemoteSharedDirs)
	}
	if it0.Enabled {
		t.Error("没有已配对设备时 共享目录 应置灰")
	}
	if len(it0.Children) != 0 {
		t.Errorf("没有设备时子项应为空，得到 %d 项", len(it0.Children))
	}

	// 有 2 台设备（一台在线、一台离线）：子菜单正好 2 项，标签是设备名
	var gotDevice, gotDir string
	m := BuildMenu(Model{
		Devices: []Device{
			{ID: "id-bed-mac", Name: "卧室-Mac", Online: true},
			{ID: "id-study-pc", Name: "书房-PC", Online: false},
		},
		RemoteShared: map[string][]RemoteSharedEntry{
			"id-bed-mac": {
				{Path: `D:\Files`, Access: "rw"},
				{Path: `D:\Share\ro`, Access: "ro"},
			},
		},
		SharedDirs:            []string{"/tmp/demo"},
		OnOpenRemoteSharedDir: func(device, dir string) { gotDevice, gotDir = device, dir },
	})
	it, ok := findItem(m, LabelRemoteSharedDirs)
	if !ok {
		t.Fatalf("缺少菜单项 %q", LabelRemoteSharedDirs)
	}
	if !it.Enabled {
		t.Error("有设备时 共享目录 应可点")
	}
	if len(it.Children) != 2 {
		t.Fatalf("子项应有 2 台设备，得到 %d 项：%v", len(it.Children), labels(it.Children))
	}
	devIt := it.Children[0]
	if devIt.Label != "卧室-Mac" || !devIt.Enabled || !devIt.HasSubmenu {
		t.Errorf("在线设备项应可点且带子菜单：%+v", devIt)
	}
	if len(devIt.Children) != 2 {
		t.Fatalf("在线设备的目录子菜单应有 2 项，得到 %v", labels(devIt.Children))
	}
	if devIt.Children[0].Label != `D:\Files（读写）` || !devIt.Children[0].Enabled {
		t.Errorf("目录项标签应为路径+权限括注：%+v", devIt.Children[0])
	}
	if devIt.Children[1].Label != `D:\Share\ro（只读）` {
		t.Errorf("只读目录项标签不对：%+v", devIt.Children[1])
	}
	if devIt.Children[0].Action == nil {
		t.Fatal("目录项应有动作")
	}
	devIt.Children[0].Action()
	if gotDevice != "id-bed-mac" || gotDir != `D:\Files` {
		t.Errorf("点目录项应回调 (设备ID, 目录路径)，得到 (%q, %q)", gotDevice, gotDir)
	}

	off := it.Children[1]
	if off.Label != "书房-PC（离线）" || off.Enabled {
		t.Errorf("离线设备项应括注离线且置灰：%+v", off)
	}
	if off.HasSubmenu || len(off.Children) != 0 {
		t.Errorf("离线设备不该有子菜单：%+v", off)
	}

	// 即使本机 SharedDirs 非空，子项里也不能出现任何本机目录路径（数据源是主机列表）
	for _, c := range it.Children {
		if c.Label == "/tmp/demo" {
			t.Errorf("子项里出现了本机目录路径 %q，数据源应为主机列表：%v", c.Label, labels(it.Children))
		}
	}
}

// 在线设备但目录列表为空 → 子菜单一项不可点的「（未共享目录）」；缓存里还没有
// 这台设备（还没拉到）→ 一项不可点的「（正在读取…）」，两者不能混为一谈。
func TestBuildMenuRemoteSharedEmptyAndPending(t *testing.T) {
	m := BuildMenu(Model{
		Devices: []Device{
			{ID: "a", Name: "已共享完", Online: true},
			{ID: "b", Name: "还没拉到", Online: true},
		},
		RemoteShared: map[string][]RemoteSharedEntry{"a": {}},
	})
	it, ok := findItem(m, LabelRemoteSharedDirs)
	if !ok {
		t.Fatalf("缺少菜单项 %q", LabelRemoteSharedDirs)
	}
	if len(it.Children) != 2 {
		t.Fatalf("应有 2 台设备，得到 %d", len(it.Children))
	}
	empty := it.Children[0]
	if !empty.HasSubmenu || len(empty.Children) != 1 {
		t.Fatalf("空列表设备应有一项占位子菜单：%+v", empty)
	}
	if empty.Children[0].Label != Label(KeyNoSharedDirs) || empty.Children[0].Enabled || empty.Children[0].Action != nil {
		t.Errorf("空列表占位项应不可点且无动作：%+v", empty.Children[0])
	}
	pending := it.Children[1]
	if !pending.HasSubmenu || len(pending.Children) != 1 {
		t.Fatalf("未拉到设备应有一项占位子菜单：%+v", pending)
	}
	if pending.Children[0].Label != Label(KeyLoadingShared) || pending.Children[0].Enabled {
		t.Errorf("未拉到占位项应不可点：%+v", pending.Children[0])
	}
	if pending.Children[0].Label == empty.Children[0].Label {
		t.Error("「未共享目录」与「正在读取」不能是同一个占位")
	}
}

// ControlError 非空时状态行下面多一行不可点的原因行；空时不出现（菜单项顺序不变）。
func TestBuildMenuControlErrorLine(t *testing.T) {
	base := BuildMenu(Model{OnlineCount: 1})
	withErr := BuildMenu(Model{OnlineCount: 1, ControlError: "err.input.permissionDenied：请到 系统设置 …"})
	if len(withErr) != len(base)+1 {
		t.Fatalf("带原因行应比平常多 1 项：got %d want %d", len(withErr), len(base)+1)
	}
	if withErr[1].IsStatus == false || withErr[1].Enabled {
		t.Errorf("原因行应为不可点的状态行：%+v", withErr[1])
	}
	if !strings.Contains(withErr[1].Label, ControlErrorFormat) || !strings.Contains(withErr[1].Label, "辅助功能") {
		t.Errorf("原因行文案不对：%q", withErr[1].Label)
	}
	if strings.Contains(withErr[1].Label, "err.input.permissionDenied") {
		t.Errorf("原因行不应露出键名：%q", withErr[1].Label)
	}
	// 去掉原因行之后其余项与不带原因时逐项一致（顺序不受影响）。
	rest := append([]Item{}, withErr[:1]...)
	rest = append(rest, withErr[2:]...)
	for i := range base {
		if rest[i].Label != base[i].Label {
			t.Errorf("第 %d 项 = %q，期望 %q", i, rest[i].Label, base[i].Label)
		}
	}
}

// 有 OnOpenAccessibility（macOS）时，键鼠控制失败那行可点，点了走该回调；
// 没有该回调时仍是不可点的状态行（Checkable 行为不回归）。
func TestBuildMenuControlErrorLineClickableWithAccessibility(t *testing.T) {
	clicked := 0
	m := Model{
		OnlineCount:         1,
		ControlError:        "err.input.permissionDenied：请到 系统设置 → 隐私与安全性 → 辅助功能 里勾选 LanLink",
		OnOpenAccessibility: func() { clicked++ },
	}
	items := BuildMenu(m)
	if len(items) < 2 {
		t.Fatalf("菜单项太少：%d", len(items))
	}
	row := items[1]
	// 文案来自词条（main 的语言机制），不是把错误串原样摆上去。
	if want := controlErrorLine("err.input.permissionDenied"); row.Label != want {
		t.Errorf("原因行文案应走词条：got %q want %q", row.Label, want)
	}
	if !row.Enabled {
		t.Errorf("有 OnOpenAccessibility 时原因行应可点：%+v", row)
	}
	if row.IsStatus {
		t.Errorf("可点的原因行不应标 IsStatus：%+v", row)
	}
	if row.Action == nil {
		t.Fatalf("原因行缺 Action")
	}
	row.Action()
	if clicked != 1 {
		t.Errorf("Action 应触发 OnOpenAccessibility 一次，实际 %d", clicked)
	}
	// 没有回调时退回不可点状态行。
	items2 := BuildMenu(Model{OnlineCount: 1, ControlError: "err.input.permissionDenied"})
	if items2[1].Enabled || !items2[1].IsStatus || items2[1].Action != nil {
		t.Errorf("无回调时应为不可点状态行：%+v", items2[1])
	}
}
