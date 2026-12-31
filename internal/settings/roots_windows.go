//go:build windows

package settings

import "golang.org/x/sys/windows"

// platformRoots 返回 Windows 的根层入口（所有盘符，形如 `C:\`）。
func platformRoots() []string {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		return nil
	}
	var out []string
	for i := 0; i < 26; i++ {
		if mask&(1<<uint(i)) == 0 {
			continue
		}
		out = append(out, string(rune('A'+i))+`:\`)
	}
	return out
}
