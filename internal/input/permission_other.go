//go:build !darwin

package input

// PromptPermission 在非 macOS 平台是空操作：Windows 走 SendInput，没有系统级
// 「辅助功能」授权概念，恒返回 false（不弹任何系统对话框）。
func PromptPermission() bool { return false }

// OpenAccessibilitySettings 在非 macOS 平台没有对应系统面板，返回 ErrUnsupported。
func OpenAccessibilitySettings() error { return ErrUnsupported }
