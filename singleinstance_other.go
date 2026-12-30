//go:build !windows

package main

// acquireSingleInstance 在非 Windows 平台不做额外判断：
// 单实例仍由 Wails 自带的 SingleInstanceOptions 处理（darwin 工作正常）。
func acquireSingleInstance(string) (release func(), already bool) {
	return func() {}, false
}
