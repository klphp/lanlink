//go:build windows

package input

import (
	"strings"
	"syscall"
	"unsafe"
)

var (
	procGetCursorPos     = syscall.NewLazyDLL("user32.dll").NewProc("GetCursorPos")
	procGetAsyncKeyState = syscall.NewLazyDLL("user32.dll").NewProc("GetAsyncKeyState")
)

type winPoint struct{ X, Y int32 }

type windowsSampler struct{}

func platformSampler() Sampler { return &windowsSampler{} }

func (s *windowsSampler) Permission() (bool, error) { return true, nil }

func (s *windowsSampler) Cursor() (int, int) {
	var pt winPoint
	if r, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); r == 0 {
		return 0, 0
	}
	return int(pt.X), int(pt.Y)
}

func (s *windowsSampler) Button(btn int) bool {
	vk := uintptr(0x01) // VK_LBUTTON
	if btn == 1 {
		vk = 0x02 // VK_RBUTTON
	}
	r, _, _ := procGetAsyncKeyState.Call(vk)
	return r&0x8000 != 0
}

func (s *windowsSampler) KeyState(code int) bool {
	if _, ok := windowsKeyNames[code]; !ok {
		return false
	}
	r, _, _ := procGetAsyncKeyState.Call(uintptr(code))
	return r&0x8000 != 0
}

func (s *windowsSampler) KeyName(code int) (string, bool) {
	name, ok := windowsKeyNames[code]
	return name, ok
}

// windowsKeyNames 虚拟键码 → robotgo 键名（只列可打印键与常用控制键）。
var windowsKeyNames = func() map[int]string {
	m := map[int]string{
		0x0D: "enter", 0x20: "space", 0x08: "backspace", 0x09: "tab", 0x1B: "esc",
		0x25: "left", 0x26: "up", 0x27: "right", 0x28: "down",
		0x10: "shift", 0x11: "ctrl", 0x12: "alt",
	}
	for c := 0x41; c <= 0x5A; c++ {
		m[c] = strings.ToLower(string(rune(c)))
	}
	for c := 0x30; c <= 0x39; c++ {
		m[c] = string(rune(c))
	}
	return m
}()
