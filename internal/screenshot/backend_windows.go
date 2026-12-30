//go:build windows

package screenshot

import (
	"fmt"
	"image"
	"syscall"
	"unsafe"
)

// Windows 后端：显示器枚举走 EnumDisplayMonitors / GetMonitorInfoW（顺序与
// 截图库的 GetDisplayBounds 下标一致），DPI 走 shcore 的 GetDpiForMonitor
// （Win8.1 以下取不到就按 96 DPI）。
//
// 权限：Windows 没有系统级的「屏幕录制」授权，普通桌面程序可直接抓屏，
// Permission 恒为 true；抓屏失败时返回带系统错误的原因，不用笼统文案。

var (
	user32               = syscall.NewLazyDLL("user32.dll")
	procEnumDisplayMon   = user32.NewProc("EnumDisplayMonitors")
	procGetMonitorInfoW  = user32.NewProc("GetMonitorInfoW")
	shcore               = syscall.NewLazyDLL("shcore.dll")
	procGetDpiForMonitor = shcore.NewProc("GetDpiForMonitor")
)

const (
	monitorInfoFlagPrimary = 0x1
	mdTEffectiveDPI        = 0
)

type rect struct {
	Left, Top, Right, Bottom int32
}

type monitorInfoEx struct {
	CbSize    uint32
	RcMonitor rect
	RcWork    rect
	DwFlags   uint32
	SzDevice  [32]uint16
}

type windowsBackend struct{}

func platformBackend() Backend { return windowsBackend{} }

// displaysRaw 枚举所有显示器，按 EnumDisplayMonitors 的回调顺序返回。
func (windowsBackend) displaysRaw() []Display {
	var out []Display
	cb := syscall.NewCallback(func(hMonitor uintptr, hdc uintptr, lprc *rect, data uintptr) uintptr {
		var mi monitorInfoEx
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		r, _, _ := procGetMonitorInfoW.Call(hMonitor, uintptr(unsafe.Pointer(&mi)))
		if r == 0 {
			return 1
		}
		name := syscall.UTF16ToString(mi.SzDevice[:])
		w := int(mi.RcMonitor.Right - mi.RcMonitor.Left)
		h := int(mi.RcMonitor.Bottom - mi.RcMonitor.Top)
		scale := 1.0
		var dx, dy uint32
		if procGetDpiForMonitor.Find() == nil {
			hr, _, _ := procGetDpiForMonitor.Call(hMonitor, mdTEffectiveDPI,
				uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy)))
			if hr == 0 && dx > 0 {
				scale = float64(dx) / 96.0
			}
		}
		out = append(out, Display{
			ID:      name,
			Name:    name,
			Width:   w,
			Height:  h,
			Primary: mi.DwFlags&monitorInfoFlagPrimary != 0,
			Scale:   scale,
		})
		return 1
	})
	procEnumDisplayMon.Call(0, 0, cb, 0)
	return out
}

// Displays 枚举显示器。
func (b windowsBackend) Displays() ([]Display, error) {
	return b.displaysRaw(), nil
}

// Grab 按显示器 ID 抓像素：ID 是设备名（\\.\DISPLAY1），换成下标交给截图库。
func (b windowsBackend) Grab(displayID string) (*image.RGBA, error) {
	for i, d := range b.displaysRaw() {
		if d.ID != displayID {
			continue
		}
		img, err := captureDisplay(i)
		if err != nil {
			return nil, fmt.Errorf("%w：%v", ErrCaptureFailed, err)
		}
		return img, nil
	}
	return nil, fmt.Errorf("%w：找不到显示器 %s", ErrDisplayNotFound, displayID)
}

// Permission Windows 无屏幕录制授权概念，恒为允许。
func (windowsBackend) Permission() (bool, error) { return true, nil }
