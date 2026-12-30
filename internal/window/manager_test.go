package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/klphp/lanlink/internal/config"
)

// 这个文件守三件事：
//
//  1. 主窗口的认定规则（MainWindowName / isMainWindow 两边一致）
//  2. 托盘常驻之后「关窗口不再退出应用」——这是真机上也很难一眼看出的
//     默认行为变更：一旦有人把 Quit() 或 ApplicationShouldTerminateAfterLastWindowClosed
//     改回 true，进程会在关掉设置窗口后静默消失，而单测照样全绿。
//  3. 解析父窗口时不能把「正在打开的那个窗口自己」当父窗口。托盘常驻下
//     没有别的窗口时 Current() 返回的正是它自己，不排除就是
//     attachChildWindow(self, self)，AppKit 直接 SIGSEGV（P0，真机复现过）。

func cfgWith(windows map[string]config.Window) config.WindowsConfig {
	return config.WindowsConfig{Windows: windows}
}

func TestIsMainWindowByFlag(t *testing.T) {
	m := &Manager{cfg: cfgWith(map[string]config.Window{
		"main":     {Title: "Main", Main: true},
		"settings": {Title: "Settings"},
	})}

	if !m.isMainWindow("main") {
		t.Fatal("标了 main: true 的窗口是主窗口")
	}
	if m.isMainWindow("settings") {
		t.Fatal("子窗口不算主窗口")
	}
}

// 没标 main: true、但名字叫 main 的窗口，也要算主窗口（Main() 会打开它）。
func TestIsMainWindowFallbackByName(t *testing.T) {
	m := &Manager{cfg: cfgWith(map[string]config.Window{
		"main": {Title: "Main"},
	})}

	if !m.isMainWindow("main") {
		t.Fatal("名为 main 的窗口（未标 main: true）也必须算主窗口")
	}
}

// 配置里没有主窗口时谁都不算主窗口。
func TestIsMainWindowWhenNoMain(t *testing.T) {
	m := &Manager{cfg: cfgWith(map[string]config.Window{
		"settings": {Title: "Settings"},
	})}

	for _, name := range []string{"settings", "main", ""} {
		if m.isMainWindow(name) {
			t.Fatalf("%q 不该被当成主窗口", name)
		}
	}
}

// 托盘常驻：关窗口（哪怕是主窗口）不退出应用，只有托盘菜单的「退出 LanLink」
// 或 macOS 的 Cmd+Q 才退出。
//
// 用读源码的方式锁住：这两处都是「改一个词就改变整个进程生命周期」的开关，
// 单测里没有真窗口可关，只能锚到语句本身。
func TestCloseWindowDoesNotQuitApp(t *testing.T) {
	root := filepath.Join("..", "..")
	manager, err := os.ReadFile(filepath.Join(root, "internal", "window", "manager.go"))
	if err != nil {
		t.Fatalf("读 manager.go 失败: %v", err)
	}
	if strings.Contains(string(manager), ".Quit()") {
		t.Fatal("manager.go 里不该再出现 .Quit()：关窗口不能退出应用（托盘常驻）")
	}

	main, err := os.ReadFile(filepath.Join(root, "main.go"))
	if err != nil {
		t.Fatalf("读 main.go 失败: %v", err)
	}
	src := string(main)
	// 去掉行尾注释再判，避免注释里的 false 被当成真开关
	lines := strings.Split(src, "\n")
	hasFalse := false
	hasDisableQuitLastWindow := false
	for _, ln := range lines {
		code := ln
		if i := strings.Index(code, "//"); i >= 0 {
			code = code[:i]
		}
		if strings.Contains(code, "ApplicationShouldTerminateAfterLastWindowClosed: true") {
			t.Fatal("ApplicationShouldTerminateAfterLastWindowClosed 必须是 false：否则关掉设置窗口进程就没了")
		}
		if strings.Contains(code, "ApplicationShouldTerminateAfterLastWindowClosed: false") {
			hasFalse = true
		}
		if strings.Contains(code, "DisableQuitOnLastWindowClosed: true") {
			hasDisableQuitLastWindow = true
		}
	}
	if !hasFalse {
		t.Fatal("main.go 里没找到 ApplicationShouldTerminateAfterLastWindowClosed: false（写法变了？）")
	}
	if !hasDisableQuitLastWindow {
		t.Fatal("main.go 里没找到 Windows/Linux 的 DisableQuitOnLastWindowClosed: true：Windows/Linux 关掉最后一个窗口会直接退出（PostQuitMessage），托盘常驻失效；写法变了也要报出来")
	}
	// 启动不该自动开主窗口
	if strings.Contains(src, "windowManager.Main()") {
		t.Fatal("启动不该调用 windowManager.Main()：托盘常驻，启动只出托盘图标")
	}
}

// fakeWindow 只为 Name() 存在：application.Window 接口有几十个方法，
// resolveParent 只用到 Name()。内嵌 nil 接口提供其余方法，测试里若误调别的
// 会直接 nil panic，正好暴露用了不该用的方法。
type fakeWindow struct {
	application.Window
	name string
}

func (f *fakeWindow) Name() string { return f.name }

// 托盘常驻：main 没打开时打开 settings，Current() 返回的正是 settings 自己。
// 这是 P0 崩溃点 —— resolveParent 必须返回 nil（Open 走「退化成普通窗口」
// 分支），绝不能把 self 当父窗口（attachChildWindow(self, self) → SIGSEGV）。
func TestResolveParentExcludesSelfWhenMainNotOpen(t *testing.T) {
	settings := &fakeWindow{name: "settings"}
	def := config.Window{Title: "设置", Modal: true, Parent: "main"}
	m := &Manager{
		cfg:           cfgWith(map[string]config.Window{"settings": def}),
		open:          map[string]application.Window{"settings": settings},
		currentWindow: func() application.Window { return settings },
	}

	if got := m.resolveParent(def, settings); got != nil {
		t.Fatalf("父窗口不能是窗口自己（拿到 %q），否则 attachChildWindow(self, self) 会崩", got.Name())
	}
}

// main 开着时，settings 仍按原样挂成 main 的子窗口（modal 遮罩行为不变）。
func TestResolveParentUsesMainWhenOpen(t *testing.T) {
	mainWin := &fakeWindow{name: "main"}
	settings := &fakeWindow{name: "settings"}
	def := config.Window{Title: "设置", Modal: true, Parent: "main"}
	m := &Manager{
		cfg:           cfgWith(map[string]config.Window{"main": {Title: "LanLink", Main: true}, "settings": def}),
		open:          map[string]application.Window{"main": mainWin, "settings": settings},
		currentWindow: func() application.Window { return settings },
	}

	got := m.resolveParent(def, settings)
	if got == nil {
		t.Fatal("main 开着时 settings 必须挂成它的子窗口")
	}
	if got.Name() != "main" {
		t.Fatalf("父窗口应为 main，拿到 %q", got.Name())
	}
}

// 配置的 parent 指向自己、且没有别的窗口时，同样不能把 self 交出去。
func TestResolveParentExcludesSelfAsExplicitParent(t *testing.T) {
	settings := &fakeWindow{name: "settings"}
	def := config.Window{Title: "设置", Modal: true, Parent: "settings"}
	m := &Manager{
		cfg:           cfgWith(map[string]config.Window{"settings": def}),
		open:          map[string]application.Window{"settings": settings},
		currentWindow: func() application.Window { return settings },
	}

	if got := m.resolveParent(def, settings); got != nil {
		t.Fatalf("显式 parent 就是自己时也要排除，拿到 %q", got.Name())
	}
}

// 兜底遍历 m.open 时也要跳过自己：托盘常驻下 open 里只有 settings，
// 这条兜底不排除的话会把 self 重新捡回来，前面的排除全白做。
func TestResolveParentFallbackSkipsSelf(t *testing.T) {
	settings := &fakeWindow{name: "settings"}
	clipboard := &fakeWindow{name: "clipboard"}
	def := config.Window{Title: "设置", Modal: true}
	m := &Manager{
		cfg: cfgWith(map[string]config.Window{
			"settings":  def,
			"clipboard": {Title: "剪贴板历史"},
		}),
		open: map[string]application.Window{
			"settings":  settings,
			"clipboard": clipboard,
		},
		currentWindow: func() application.Window { return nil }, // 没有活动窗口，只能走兜底
	}

	got := m.resolveParent(def, settings)
	if got == nil || got.Name() != "clipboard" {
		t.Fatalf("兜底应挑到 clipboard（不能挑到 settings 自己），拿到 %v", got)
	}
}
