package window

import (
	"testing"

	"github.com/klphp/lanlink/internal/config"
)

// 这个测试守护 docs/rules.md 规则 8 里那句「关主窗口必须退出应用」。
//
// 为什么要单独锁住它：macOS 有 ApplicationShouldTerminateAfterLastWindowClosed
// 兜着，所以在 Mac 上开发时「关窗退出」看起来是免费的。Windows 没有这个机制，
// 判定错了就只有关闭窗口后的僵尸进程，而这台机器上永远测不出来 —— 创建、
// 编译、单测全是绿的，用户那边表现为「双击没反应」。

func cfgWith(windows map[string]config.Window) config.WindowsConfig {
	return config.WindowsConfig{Windows: windows}
}

func TestIsMainWindowByFlag(t *testing.T) {
	m := &Manager{cfg: cfgWith(map[string]config.Window{
		"main":     {Title: "Main", Main: true},
		"settings": {Title: "Settings"},
	})}

	if !m.isMainWindow("main") {
		t.Fatal("标了 main: true 的窗口关闭时必须退出应用（Windows 上没有别的机制会退）")
	}
	if m.isMainWindow("settings") {
		t.Fatal("子窗口关闭不能退出应用")
	}
}

// 没标 main: true、但名字叫 main 的窗口，Main() 会打开它 ——
// 关闭时的判定必须和它一致，否则这类应用会漏掉退出。
func TestIsMainWindowFallbackByName(t *testing.T) {
	m := &Manager{cfg: cfgWith(map[string]config.Window{
		"main": {Title: "Main"},
	})}

	if !m.isMainWindow("main") {
		t.Fatal("名为 main 的窗口（未标 main: true）也必须算主窗口")
	}
}

// 配置里没有主窗口时谁都不算主窗口：这时 Main() 会直接报错，
// 不该顺手把随便哪个窗口的关闭当成退出。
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
