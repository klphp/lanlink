package autostart

import "fmt"

// 按 m.goos 分发到各平台实现；没实现的平台一律 ErrUnsupported。
func platformEnable(m *Manager) error {
	switch m.goos {
	case "darwin":
		return m.enableDarwin()
	case "windows":
		return m.enableWindows()
	default:
		return fmt.Errorf("%w：平台 %s 不支持开机自启动", ErrUnsupported, m.goos)
	}
}

func platformDisable(m *Manager) error {
	switch m.goos {
	case "darwin":
		return m.disableDarwin()
	case "windows":
		return m.disableWindows()
	default:
		return fmt.Errorf("%w：平台 %s 不支持开机自启动", ErrUnsupported, m.goos)
	}
}

func platformStatus(m *Manager) (bool, error) {
	switch m.goos {
	case "darwin":
		return m.statusDarwin()
	case "windows":
		return m.statusWindows()
	default:
		return false, fmt.Errorf("%w：平台 %s 不支持开机自启动", ErrUnsupported, m.goos)
	}
}
