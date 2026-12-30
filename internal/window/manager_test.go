package window

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klphp/lanlink/internal/config"
)

// 这个文件守两件事：
//
//  1. 主窗口的认定规则（MainWindowName / isMainWindow 两边一致）
//  2. 托盘常驻之后「关窗口不再退出应用」——这是真机上也很难一眼看出的
//     默认行为变更：一旦有人把 Quit() 或 ApplicationShouldTerminateAfterLastWindowClosed
//     改回 true，进程会在关掉设置窗口后静默消失，而单测照样全绿。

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
	}
	if !hasFalse {
		t.Fatal("main.go 里没找到 ApplicationShouldTerminateAfterLastWindowClosed: false（写法变了？）")
	}
	// 启动不该自动开主窗口
	if strings.Contains(src, "windowManager.Main()") {
		t.Fatal("启动不该调用 windowManager.Main()：托盘常驻，启动只出托盘图标")
	}
}
