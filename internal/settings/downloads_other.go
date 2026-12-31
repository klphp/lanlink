//go:build !windows

package settings

// platformDownloadsDir 非 Windows 平台不用 Known Folder：接收目录默认值
// 固定是家目录内的 ~/Downloads/LanLink。
func platformDownloadsDir() string { return "" }
