package tray

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var enLabels = map[string]string{
	KeyStatusFormat:            "LanLink · Online · %d devices",
	KeyControlErrorFmt:         "Remote control didn't start: %s",
	KeyControl:                 "Keyboard & mouse control",
	KeyCapture:                 "Screenshot",
	KeySendFiles:               "Send files…",
	KeySharedDirs:              "Shared folders",
	KeyRemoteSettings:          "Remote settings",
	KeyMySharedDirs:            "My shared folders",
	KeyOpenScreenshotDir:       "Open screenshot folder",
	KeyViewClipboard:           "View clipboard content",
	KeySettings:                "Settings",
	KeyQuit:                    "Quit LanLink",
	KeyOfflineSuffix:           " (offline)",
	KeyNoSharedDirs:            "(no shared folders)",
	KeyLoadingShared:           "(loading…)",
	KeyDirFormat:               "%s (%s)",
	KeyAccessRO:                "Read-only",
	KeyAccessRW:                "Read/write",
	KeyAccessModify:            "All",
	KeyModeKeyboard:            "Keyboard control",
	KeyModeMouse:               "Mouse control",
	KeyModeBoth:                "Keyboard & mouse",
	KeyModeOff:                 "Off",
	KeyDisplayFormat:           "Display %s",
	KeyPrimarySuffix:           " (primary)",
	KeyControlErrorPermission:  "Accessibility permission is missing — tick LanLink in System Settings",
	KeyControlErrorUnsupported: "Remote control isn't supported on this computer",
}

func sampleModel() Model {
	return Model{
		OnlineCount: 2,
		Devices: []Device{
			{ID: "d1", Name: "imac", Online: true},
			{ID: "d2", Name: "win", Online: false},
		},
		RemoteShared: map[string][]RemoteSharedEntry{
			"d1": {{Path: "/Volumes/E", Access: "modify"}},
		},
		SharedDirs:     []string{"/tmp/share"},
		ControlError:   "",
		ControlModes:   map[string]string{"d1": ControlModeKeyboard},
		OnOpenSettings: func() {},
	}
}

// 托盘文案跟随界面语言：SetLabels(英文) 之后 BuildMenu 出的标签就是英文，
// 切回中文（SetLabels(nil)）立刻回到默认中文原文。
func TestTrayLabelsFollowLocale(t *testing.T) {
	defer SetLabels(nil)
	SetLabels(enLabels)

	menu := BuildMenu(sampleModel())
	if first := menu[0].Label; first != "LanLink · Online · 2 devices" {
		t.Errorf("状态行应走词条，实际 %q", first)
	}
	for _, want := range []string{
		"Keyboard & mouse control", "Screenshot", "Send files…", "Shared folders",
		"Remote settings", "My shared folders", "Open screenshot folder",
		"View clipboard content", "Settings", "Quit LanLink",
	} {
		if !hasLabel(menu, want) {
			t.Errorf("英文词条下应出现菜单项 %q", want)
		}
	}
	for _, label := range []string{"键盘鼠标控制", "屏幕截图", "退出 LanLink", "设置选项"} {
		if hasLabel(menu, label) {
			t.Errorf("英文词条下不应再出现中文 %q", label)
		}
	}

	// 离线括注（拼接串）走词条；在线设备不带括注。
	if _, ok := findDeep(menu, "imac"); !ok {
		t.Error("在线设备应显示裸名字 imac")
	}
	if _, ok := findDeep(menu, "win (offline)"); !ok {
		t.Error("离线设备应带英文离线括注 win (offline)")
	}

	// 三级菜单里的目录项 = 路径 + 权限档，都走词条。
	shared, ok := findItem(menu, "Shared folders")
	if !ok || len(shared.Children) == 0 {
		t.Fatal("缺少英文「Shared folders」或其子菜单")
	}
	dev := shared.Children[0]
	if dev.Label != "imac" {
		t.Errorf("子菜单设备标签不符：%q", dev.Label)
	}
	if len(dev.Children) != 1 || dev.Children[0].Label != "/Volumes/E (All)" {
		t.Errorf("目录项应走 dirFormat + 权限档词条，实际 %+v", dev.Children)
	}
	// 离线设备在共享目录子菜单里也带离线括注。
	if shared.Children[1].Label != "win (offline)" || shared.Children[1].Enabled {
		t.Errorf("离线设备项应置灰并带离线括注，实际 %+v", shared.Children[1])
	}

	// 键鼠控制模式标签走词条。
	ctl, _ := findItem(menu, "Keyboard & mouse control")
	if ctl.Children[0].Children[0].Label != "Keyboard control" {
		t.Errorf("模式标签应走词条，实际 %q", ctl.Children[0].Children[0].Label)
	}

	// 失败原因行 = 前缀词条 + 原因（已知键翻成句子，不把 err.input.* 键名显示给用户）。
	m := sampleModel()
	m.ControlError = "err.input.permissionDenied：系统未授权"
	if !hasLabel(BuildMenu(m), "Remote control didn't start: Accessibility permission is missing — tick LanLink in System Settings") {
		t.Error("键鼠控制失败原因行应走词条短句（不能露出 err.input.permissionDenied 键名）")
	}
	if hasLabel(BuildMenu(m), "Remote control didn't start: err.input.permissionDenied") {
		t.Error("失败原因行不应把键名原样显示")
	}

	// 「（未共享目录）」：已拉到但空列表。
	m2 := sampleModel()
	m2.RemoteShared = map[string][]RemoteSharedEntry{"d1": {}}
	if !hasLabel(BuildMenu(m2), "(no shared folders)") {
		t.Error("无共享目录提示应走词条")
	}
	// 「（正在读取…）」：还没拉到这台设备。
	m3 := sampleModel()
	m3.RemoteShared = map[string][]RemoteSharedEntry{}
	if !hasLabel(BuildMenu(m3), "(loading…)") {
		t.Error("共享目录读取中提示应走词条")
	}

	// 切回中文：默认原文与历史逐字一致。
	SetLabels(nil)
	for k, want := range map[string]string{
		KeySettings:        "设置选项",
		KeyCapture:         "屏幕截图",
		KeyViewClipboard:   "查看剪贴板内容",
		KeyControl:         "键盘鼠标控制",
		KeyQuit:            "退出 LanLink",
		KeyOfflineSuffix:   "（离线）",
		KeyNoSharedDirs:    "（未共享目录）",
		KeyLoadingShared:   "（正在读取…）",
		KeyStatusFormat:    "LanLink · 在线 · %d 台设备",
		KeyControlErrorFmt: "键盘鼠标控制未开始：%s",
		KeyDirFormat:       "%s（%s）",
		KeyAccessModify:    "全部",
		KeyModeKeyboard:    "键盘控制",
		KeyModeOff:         "关闭",
	} {
		if got := Label(k); got != want {
			t.Errorf("默认中文 %s 应为 %q，实际 %q", k, want, got)
		}
	}
	if got := Label(KeyStatusFormat); !strings.Contains(got, "在线") {
		t.Errorf("默认状态行应含「在线」，实际 %q", got)
	}
}

// 未登记键、非 tray. 前缀键、空串都不许生效；未登记键回退键名（便于发现漏登记）。
func TestTrayLabelsIgnoresUnknownAndEmpty(t *testing.T) {
	defer SetLabels(nil)
	SetLabels(map[string]string{
		KeyQuit:        "Quit LanLink",
		"foo.bar":      "不该生效",
		"tray.unknown": "也不该生效",
		KeyCapture:     "   ",
	})
	if got := Label(KeyQuit); got != "Quit LanLink" {
		t.Errorf("已知键应生效，实际 %q", got)
	}
	if got := Label(KeyCapture); got != "屏幕截图" {
		t.Errorf("空串不该覆盖默认中文，实际 %q", got)
	}
	if got := Label("tray.notRegistered"); got != "tray.notRegistered" {
		t.Errorf("未登记键应回退键名，实际 %q", got)
	}
}

// 键鼠控制的四种模式取值（线协议）不因翻译改变，只是显示标签走词条。
func TestControlModeLabelUsesLocale(t *testing.T) {
	defer SetLabels(nil)
	SetLabels(enLabels)
	if got := modeLabel(ControlModeKeyboard); got != "Keyboard control" {
		t.Errorf("键盘控制标签应为英文，实际 %q", got)
	}
	if got := modeLabel(ControlModeOff); got != "Off" {
		t.Errorf("关闭标签应为英文，实际 %q", got)
	}
	if ControlModeKeyboard != "键盘控制" || ControlModeOff != "关闭" {
		t.Errorf("线协议取值被改动了：%q / %q", ControlModeKeyboard, ControlModeOff)
	}
}

func hasLabel(items []Item, want string) bool {
	_, ok := findDeep(items, want)
	return ok
}

// findDeep 递归找菜单项（findItem 只看一层；托盘菜单有三级）。
func findDeep(items []Item, label string) (Item, bool) {
	for _, it := range items {
		if it.Label == label {
			return it, true
		}
		if got, ok := findDeep(it.Children, label); ok {
			return got, true
		}
	}
	return Item{}, false
}

// 首次启动（locale.json 不存在、窗口还没开过）：按 resolveLocale 的结果选内置
// 兜底文案 —— 英文系统直接是英文托盘，不必等前端推。
func TestSetLocaleBasePicksLanguageBeforeFrontendPushes(t *testing.T) {
	defer SetLocaleBase("zh-CN")
	SetLocaleBase("en-US")
	if got := Label(KeyCapture); got != "Screenshot" {
		t.Errorf("英文兜底下「屏幕截图」应为 Screenshot，实际 %q", got)
	}
	if got := Label(KeyControlErrorPermission); !strings.Contains(got, "Accessibility") {
		t.Errorf("英文兜底缺少错误短句，实际 %q", got)
	}
	SetLocaleBase("zh-CN")
	if got := Label(KeyCapture); got != "屏幕截图" {
		t.Errorf("中文兜底应回到「屏幕截图」，实际 %q", got)
	}
}

// 显示器子菜单的「显示器 %s」「（主屏）」走词条，不走 main.go 里的硬编码中文。
func TestDisplayLabelsFollowLocale(t *testing.T) {
	defer SetLocaleBase("zh-CN")
	SetLocaleBase("en-US")
	if got := SprintfLabel(KeyDisplayFormat, "D2"); got != "Display D2" {
		t.Errorf("英文显示器标签应为 Display D2，实际 %q", got)
	}
	if got := Label(KeyPrimarySuffix); got != " (primary)" {
		t.Errorf("英文主屏括注应为 %q，实际 %q", " (primary)", got)
	}
	SetLocaleBase("zh-CN")
	if got := SprintfLabel(KeyDisplayFormat, "D2"); got != "显示器 D2" {
		t.Errorf("中文显示器标签应为 显示器 D2，实际 %q", got)
	}
	if got := Label(KeyPrimarySuffix); got != "（主屏）" {
		t.Errorf("中文主屏括注应为 （主屏），实际 %q", got)
	}
}

// 失败原因里的已知键翻成短句；认不出的保留原文（外部错误原样显示的既有口径）。
func TestControlErrorReasonMapping(t *testing.T) {
	defer SetLocaleBase("zh-CN")
	SetLocaleBase("zh-CN")
	if got := controlErrorLine("err.input.permissionDenied：请到 系统设置 …"); got != "键盘鼠标控制未开始：缺少「辅助功能」授权，请在系统设置里勾选 LanLink" {
		t.Errorf("权限键应翻成短句，实际 %q", got)
	}
	if got := controlErrorLine("err.input.unsupported"); got != "键盘鼠标控制未开始：本机不支持键鼠控制" {
		t.Errorf("不支持键应翻成短句，实际 %q", got)
	}
	if got := controlErrorLine("dial tcp 127.0.0.1:1: connect refused"); !strings.Contains(got, "dial tcp") {
		t.Errorf("未登记的原文应保留，实际 %q", got)
	}
}

// 内置英文兜底文案必须和前端 en-US 词条逐字一致（防两处漂移）。
func TestEnDefaultLabelsMatchLocaleFile(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "frontend", "src", "i18n", "locales", "en-US.ts"))
	if err != nil {
		t.Fatalf("读不到 en-US.ts: %v", err)
	}
	text := string(raw)
	for k, v := range enDefaultLabels {
		if !strings.Contains(text, `"`+k+`": "`) {
			t.Errorf("en-US.ts 缺词条 %s", k)
			continue
		}
		if !strings.Contains(text, v) {
			t.Errorf("en-US.ts 的 %s 与内置兜底不一致：应含 %q", k, v)
		}
	}
	for k := range defaultLabels {
		if !strings.Contains(text, `"`+k+`": "`) {
			t.Errorf("en-US.ts 缺词条 %s（中文兜底有、英文兜底漏了）", k)
		}
	}
}
