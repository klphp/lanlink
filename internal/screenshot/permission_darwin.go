//go:build darwin

package screenshot

/*
#cgo LDFLAGS: -framework CoreGraphics
#include <CoreGraphics/CoreGraphics.h>
*/
import "C"

import "os/exec"

// RequestPermissionPrompt 触发系统原生的「屏幕录制」授权对话框。
// 与 backend 里的 Permission() 不同：那个只查状态不弹框（CGPreflight…），
// 这里调 CGRequestScreenCaptureAccess，未授权时系统会弹一次带
// 「打开系统设置」按钮的对话框。已授权时直接返回 true，不弹。
func RequestPermissionPrompt() bool {
	return bool(C.CGRequestScreenCaptureAccess())
}

// OpenSystemSettings 把「系统设置 → 隐私与安全性 → 屏幕录制」面板拉到前台。
// 参数数组传递、不拼 shell；macOS 13+ 该深链会重定向到对应面板。
func OpenSystemSettings() error {
	return exec.Command(
		"open",
		"x-apple.systempreferences:com.apple.preference.security?Privacy_ScreenCapture",
	).Run()
}
