//go:build windows

package main

import (
	"golang.org/x/sys/windows"
)

// acquireSingleInstance 用命名互斥量做 Windows 单实例判定。
//
// 为什么不用 Wails v3.1.0 自带的实现：它调 CreateMutex 建了互斥量却把返回的
// handle 丢掉（`_, err := windows.CreateMutex(...)`），而命名互斥量重复创建
// 并不报错，于是第二个实例不会走「已运行」分支，两个进程并存互抢配对端口；
// 它的 release() 也因为 handle 恒为 0 而不释放。
//
// 这里拿住 handle：already=true 表示已有实例在跑（调用方应直接退出），
// 否则返回的 release 负责 CloseHandle，进程退出时系统也会回收。
func acquireSingleInstance(uniqueID string) (release func(), already bool) {
	name := "wails-app-" + uniqueID + "-sim"
	ptr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		// 名字里不该有非法字符；真错了就当作拿到锁继续跑，不让应用起不来。
		return func() {}, false
	}
	h, err := windows.CreateMutexEx(nil, ptr, 0, windows.MUTEX_ALL_ACCESS)
	if err != nil {
		if err == windows.ERROR_ALREADY_EXISTS {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
			return func() {}, true
		}
		// 其它错误（权限等）：判断不了，按「没有别的实例」继续，别把用户挡在门外。
		if h != 0 {
			return func() { _ = windows.CloseHandle(h) }, false
		}
		return func() {}, false
	}
	if h == 0 {
		return func() {}, false
	}
	return func() { _ = windows.CloseHandle(h) }, false
}
