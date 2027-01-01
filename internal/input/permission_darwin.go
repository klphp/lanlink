//go:build darwin

package input

/*
#cgo LDFLAGS: -framework CoreFoundation
#include <ApplicationServices/ApplicationServices.h>

// lnk_ax_trusted_prompt 调带 prompt 选项的 AXIsProcessTrustedWithOptions：
// 未授权时系统会弹出原生授权对话框（带「打开系统设置」按钮），返回当前是否已授权。
// 选项字典用完必须 CFRelease，否则每次调用泄漏一份。
static int lnk_ax_trusted_prompt(void) {
	CFStringRef key = kAXTrustedCheckOptionPrompt;
	CFBooleanRef val = kCFBooleanTrue;
	CFDictionaryRef opts = CFDictionaryCreate(kCFAllocatorDefault,
		(const void **)&key, (const void **)&val, 1,
		&kCFTypeDictionaryKeyCallBacks, &kCFTypeDictionaryValueCallBacks);
	if (opts == NULL) {
		return AXIsProcessTrusted() ? 1 : 0;
	}
	Boolean trusted = AXIsProcessTrustedWithOptions(opts);
	CFRelease(opts);
	return trusted ? 1 : 0;
}
*/
import "C"

import (
	"fmt"
	"os/exec"
)

// accessibilityPaneURL macOS「系统设置 → 隐私与安全性 → 辅助功能」面板的深链。
// macOS 13+ 会把旧版 preference pane 深链重定向到新的「隐私与安全性」面板。
const accessibilityPaneURL = "x-apple.systempreferences:com.apple.preference.security?Privacy_Accessibility"

// PromptPermission 触发系统原生「辅助功能」授权弹窗，返回当前是否已授权。
//
// 只查不弹的 AXIsProcessTrusted 没有引导作用；带选项的版本才会弹系统对话框
// （用户已拒绝过时系统可能不再弹，此时靠 OpenAccessibilitySettings 兜底）。
func PromptPermission() bool {
	return C.lnk_ax_trusted_prompt() != 0
}

// OpenAccessibilitySettings 把「系统设置 → 隐私与安全性 → 辅助功能」面板拉到前台。
func OpenAccessibilitySettings() error {
	// 参数数组走 open，不拼 shell。
	if err := exec.Command("open", accessibilityPaneURL).Run(); err != nil {
		return fmt.Errorf("打开辅助功能设置面板：%w", err)
	}
	return nil
}
