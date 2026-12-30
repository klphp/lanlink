//go:build windows

package uiapi

import (
	"fmt"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

// Windows 侧现状（见包注释的选型说明）：窗口枚举走 user32 EnumWindows，
// 辅助功能树（UIA）没有现成 Go 依赖，ui.tree / ui.find 返回 err.uiapi.unsupported。
// Windows 没有「辅助功能」系统级授权，Permission 恒为 true。

var (
	u32               = syscall.NewLazyDLL("user32.dll")
	procEnumWindows   = u32.NewProc("EnumWindows")
	procGetWindowTxt  = u32.NewProc("GetWindowTextW")
	procGetWndName    = u32.NewProc("GetWindowTextLengthW")
	procGetWindowPID  = u32.NewProc("GetWindowThreadProcessId")
	procIsWindowVis   = u32.NewProc("IsWindowVisible")
	procGetForeground = u32.NewProc("GetForegroundWindow")
	procGetWindowRect = u32.NewProc("GetWindowRect")
)

type winRect struct{ Left, Top, Right, Bottom int32 }

type windowsBackend struct{}

func platformBackend() Backend { return &windowsBackend{} }

func (b *windowsBackend) Permission() (bool, error) { return true, nil }

func windowText(hwnd syscall.Handle) string {
	n, _, _ := procGetWndName.Call(uintptr(hwnd))
	if n == 0 {
		return ""
	}
	buf := make([]uint16, n+1)
	procGetWindowTxt.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return syscall.UTF16ToString(buf)
}

func (b *windowsBackend) Windows() ([]Window, error) {
	fg, _, _ := procGetForeground.Call()
	var out []Window
	cb := syscall.NewCallback(func(hwnd, lparam uintptr) uintptr {
		vis, _, _ := procIsWindowVis.Call(hwnd)
		if vis == 0 {
			return 1
		}
		title := windowText(syscall.Handle(hwnd))
		if strings.TrimSpace(title) == "" {
			return 1
		}
		var pid uint32
		procGetWindowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		var r winRect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&r)))
		out = append(out, Window{
			Title:    title,
			App:      processName(uint32(pid)),
			PID:      int(pid),
			X:        int(r.Left),
			Y:        int(r.Top),
			Width:    int(r.Right - r.Left),
			Height:   int(r.Bottom - r.Top),
			Front:    hwnd == fg,
			WindowID: strconv.FormatUint(uint64(hwnd), 10),
		})
		return 1
	})
	procEnumWindows.Call(cb, 0)
	// 前台窗口排到最前（EnumWindows 按 Z 序，一般已经是，这里再稳一次）。
	for i := range out {
		if out[i].Front && i > 0 {
			w := out[i]
			copy(out[1:i+1], out[0:i])
			out[0] = w
			break
		}
	}
	if out == nil {
		out = []Window{}
	}
	return out, nil
}

func (b *windowsBackend) ResolveApp(app string) (int, error) {
	s := strings.TrimSpace(app)
	if s == "" {
		fg, _, _ := procGetForeground.Call()
		if fg == 0 {
			return 0, fmt.Errorf("%w：拿不到前台窗口", ErrAppNotFound)
		}
		var pid uint32
		procGetWindowPID.Call(fg, uintptr(unsafe.Pointer(&pid)))
		if pid == 0 {
			return 0, fmt.Errorf("%w：前台窗口没有 pid", ErrAppNotFound)
		}
		return int(pid), nil
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, nil
	}
	ws, err := b.Windows()
	if err != nil {
		return 0, err
	}
	low := strings.ToLower(s)
	for _, w := range ws {
		if strings.ToLower(w.App) == low {
			return w.PID, nil
		}
	}
	for _, w := range ws {
		if strings.Contains(strings.ToLower(w.App), low) {
			return w.PID, nil
		}
	}
	return 0, fmt.Errorf("%w：没有找到应用 %q 的窗口", ErrAppNotFound, s)
}

func (b *windowsBackend) Tree(pid int, maxDepth int) (*Node, error) {
	return nil, fmt.Errorf("%w：Windows 侧尚未接入 UI Automation（本轮只有窗口列表）", ErrUnsupported)
}
