//go:build windows

package settings

import "golang.org/x/sys/windows"

// platformDownloadsDir 返回系统「下载」Known Folder（FOLDERID_Downloads）
// 的绝对路径；用户把下载目录重定向到别的盘时返回重定向后的路径。
// 取不到时返回空串，调用方回落 ~/Downloads/LanLink。
func platformDownloadsDir() string {
	p, err := windows.KnownFolderPath(windows.FOLDERID_Downloads, 0)
	if err != nil {
		return ""
	}
	return p
}
