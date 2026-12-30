//go:build !windows

package autostart

import "fmt"

// 非 Windows 构建下 Windows 分支只是占位：按 GOOS 走到这里说明平台不对，
// 返回 unsupported（测试用 GOOS=windows 覆盖不了，所以说明清楚）。
func (m *Manager) enableWindows() error {
	return fmt.Errorf("%w：当前构建不含 Windows 注册表支持", ErrUnsupported)
}

func (m *Manager) disableWindows() error {
	return fmt.Errorf("%w：当前构建不含 Windows 注册表支持", ErrUnsupported)
}

func (m *Manager) statusWindows() (bool, error) {
	return false, fmt.Errorf("%w：当前构建不含 Windows 注册表支持", ErrUnsupported)
}
