//go:build windows

package autostart

import (
	"errors"
	"fmt"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// winRunKey 每次登录时系统会跑这个键下面的字符串值。
const (
	winRunKey  = `Software\Microsoft\Windows\CurrentVersion\Run`
	winRunName = "LanLink"
)

func (m *Manager) enableWindows() error {
	if m.exe == "" {
		return fmt.Errorf("拿不到当前可执行文件路径，无法写开机启动项")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, winRunKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表 %s 失败：%w", winRunKey, err)
	}
	defer k.Close()
	// Run 键的值是命令行字符串；带空格的路径要加引号，否则系统按空格切。
	val := `"` + strings.ReplaceAll(m.exe, `"`, `\"`) + `"`
	if err := k.SetStringValue(winRunName, val); err != nil {
		return fmt.Errorf("写注册表值 %s 失败：%w", winRunName, err)
	}
	return nil
}

func (m *Manager) disableWindows() error {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, winRunKey, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("打开注册表 %s 失败：%w", winRunKey, err)
	}
	defer k.Close()
	if err := k.DeleteValue(winRunName); err != nil && !errors.Is(err, registry.ErrNotExist) {
		return fmt.Errorf("删注册表值 %s 失败：%w", winRunName, err)
	}
	return nil
}

// statusWindows 只看值在不在；打不开键或读值出别的错就报错，不谎报 false。
func (m *Manager) statusWindows() (bool, error) {
	k, _, err := registry.CreateKey(registry.CURRENT_USER, winRunKey, registry.QUERY_VALUE)
	if err != nil {
		return false, fmt.Errorf("打开注册表 %s 失败：%w", winRunKey, err)
	}
	defer k.Close()
	_, _, err = k.GetStringValue(winRunName)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, registry.ErrNotExist) {
		return false, nil
	}
	return false, fmt.Errorf("读注册表值 %s 失败：%w", winRunName, err)
}
