//go:build windows

package services

import (
	"strings"

	"golang.org/x/sys/windows/registry"
)

// detectSystemLocale 读 Windows 界面语言名（如 zh-CN / en-US）。
// HKCU\Control Panel\International 的 LocaleName 就是 BCP 47 形式。
func detectSystemLocale() string {
	k, err := registry.OpenKey(registry.CURRENT_USER, `Control Panel\International`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetStringValue("LocaleName")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(v)
}
