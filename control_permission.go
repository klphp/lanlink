package main

import (
	"log/slog"
	"runtime"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/input"
)

// 可注入（单测替换）。默认按当前平台实现；Windows 没有「辅助功能」授权概念，
// 这套引导只在 macOS 上走。
var (
	// promptPermission 弹系统原生授权对话框（非 macOS 是空操作）。
	promptPermission = input.PromptPermission
	// openAccessibility 把系统「隐私与安全性 → 辅助功能」面板拉到前台。
	openAccessibility = input.OpenAccessibilitySettings
	// accessibilitySupported 是否走 macOS 这套授权引导。
	accessibilitySupported = runtime.GOOS == "darwin"
	// permissionThrottle 重复失败只触发一次的窗口（用户会连点）。
	permissionThrottle = 10 * time.Second
)

var (
	permMu        sync.Mutex
	permLastShown time.Time
	permNow       = time.Now
)

// promptAccessibilityPermission 在「辅助功能」未授权导致键鼠控制起不来时，
// 先弹系统原生授权对话框，再把「辅助功能」设置面板拉到前台（用户拒绝过的
// 系统不会再弹对话框，深链兜底）。节流：10 秒内重复失败只触发一次。
//
// 这个函数会阻塞（弹框/起进程），调用方必须放到 goroutine 里（见
// triggerAccessibilityGuidance）；单测直接调它并断言计数。
func promptAccessibilityPermission() {
	if !accessibilitySupported {
		return
	}
	now := permNow()
	permMu.Lock()
	if !permLastShown.IsZero() && now.Sub(permLastShown) < permissionThrottle {
		permMu.Unlock()
		return
	}
	permMu.Unlock()

	if promptPermission() {
		// 已授权（不用引导）：不占 10 秒节流窗口，下一次失败仍能正常引导。
		return
	}
	// 真正需要引导时才写时间戳，免得「已授权」白占一个窗口。
	permMu.Lock()
	permLastShown = now
	permMu.Unlock()
	if err := openAccessibility(); err != nil {
		slog.Warn("打开辅助功能设置面板失败", "err", err)
	}
}

// triggerAccessibilityGuidance 是不阻塞调用方的入口：托盘回调跑在主线程上，
// 弹系统对话框与起 open 进程都放到 goroutine，托盘菜单不会卡住。
func triggerAccessibilityGuidance() {
	go promptAccessibilityPermission()
}

// accessibilityRowAction 返回托盘原因行（「键鼠控制未开始：…」）的可点回调。
//
// 只有本机缺「辅助功能」授权（localPerm 为真）且平台支持时才返回非 nil：
// 对方设备操作权限为禁止、本机平台不支持等失败原因虽然也用同一个错误码
// err.input.permissionDenied，但那不是本机缺授权，点了开系统设置也没用，
// 因此返回 nil，托盘那行保持不可点的状态行。
func accessibilityRowAction(localPerm bool) func() {
	if !localPerm || !accessibilitySupported {
		return nil
	}
	return func() {
		// 用户显式点击：直接开设置面板（幂等），不套自动弹窗的 10 秒节流，
		// 免得刚弹过对话框后点这行像没反应。起进程放 goroutine，别堵主线程。
		go func() {
			if err := openAccessibility(); err != nil {
				slog.Warn("打开辅助功能设置面板失败", "err", err)
			}
		}()
	}
}
