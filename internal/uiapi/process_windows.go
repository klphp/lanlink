//go:build windows

package uiapi

import (
	"syscall"
	"unsafe"
)

const (
	th32csSnapProcess  = 0x00000002
	processQueryLimBuf = 0x1000
)

type processEntry32 struct {
	Size            uint32
	Usage           uint32
	ProcessID       uint32
	DefaultHeapID   uintptr
	ModuleID        uint32
	Threads         uint32
	ParentProcessID uint32
	PriClassBase    int32
	Flags           uint32
	ExeFile         [260]uint16
}

var (
	k32              = syscall.NewLazyDLL("kernel32.dll")
	procCreateSnap   = k32.NewProc("CreateToolhelp32Snapshot")
	procProc32FirstW = k32.NewProc("Process32FirstW")
	procProc32NextW  = k32.NewProc("Process32NextW")
)

// processName 用 Toolhelp32 快照取 pid 的可执行文件名（去掉 .exe）。
// 取不到返回空串（不报错：窗口列表里 App 留空比整个调用失败有用）。
func processName(pid uint32) string {
	snap, _, _ := procCreateSnap.Call(th32csSnapProcess, 0)
	if snap == uintptr(syscall.InvalidHandle) || snap == 0 {
		return ""
	}
	defer syscall.CloseHandle(syscall.Handle(snap))
	var e processEntry32
	e.Size = uint32(unsafe.Sizeof(e))
	r, _, _ := procProc32FirstW.Call(snap, uintptr(unsafe.Pointer(&e)))
	for r != 0 {
		if e.ProcessID == pid {
			return trimExe(syscall.UTF16ToString(e.ExeFile[:]))
		}
		r, _, _ = procProc32NextW.Call(snap, uintptr(unsafe.Pointer(&e)))
	}
	return ""
}

func trimExe(s string) string {
	if len(s) >= 4 && (s[len(s)-4:] == ".exe" || s[len(s)-4:] == ".EXE") {
		return s[:len(s)-4]
	}
	return s
}

var _ = processQueryLimBuf
