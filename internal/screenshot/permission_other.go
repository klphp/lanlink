//go:build !darwin

package screenshot

// RequestPermissionPrompt 非 macOS 没有屏幕录制授权概念（Windows 抓屏
// 无需授权），没什么可弹的。
func RequestPermissionPrompt() bool { return true }

// OpenSystemSettings 非 macOS 没有对应的系统设置面板。
func OpenSystemSettings() error { return ErrUnsupported }
