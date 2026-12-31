//go:build darwin

package input

/*
#cgo LDFLAGS: -framework ApplicationServices
#include <ApplicationServices/ApplicationServices.h>

static int lnk_cursor(int *x, int *y) {
	CGEventRef ev = CGEventCreate(NULL);
	if (ev == NULL) {
		return 0;
	}
	CGPoint p = CGEventGetLocation(ev);
	CFRelease(ev);
	*x = (int)p.x;
	*y = (int)p.y;
	return 1;
}

static int lnk_mouse_down(int right) {
	CGEventSourceStateID st = kCGEventSourceStateCombinedSessionState;
	return CGEventSourceButtonState(st, right ? kCGMouseButtonRight : kCGMouseButtonLeft) ? 1 : 0;
}

static int lnk_key_down(int code) {
	return CGEventSourceKeyState(kCGEventSourceStateHIDSystemState, (CGKeyCode)code) ? 1 : 0;
}
*/
import "C"

// darwinKeyNames macOS 虚拟键码 → robotgo 键名（只列可打印键与常用控制键）。
var darwinKeyNames = map[int]string{
	0: "a", 1: "s", 2: "d", 3: "f", 4: "h", 5: "g", 6: "z", 7: "x", 8: "c", 9: "v",
	11: "b", 12: "q", 13: "w", 14: "e", 15: "r", 16: "y", 17: "t",
	18: "1", 19: "2", 20: "3", 21: "4", 22: "6", 23: "5", 25: "9", 26: "7", 28: "8", 29: "0",
	36: "enter", 48: "tab", 49: "space", 51: "backspace", 53: "esc",
	123: "left", 124: "right", 125: "down", 126: "up",
	55: "cmd", 56: "shift", 58: "alt", 59: "ctrl",
}

type darwinSampler struct{}

func platformSampler() Sampler { return &darwinSampler{} }

func (s *darwinSampler) Permission() (bool, error) { return platformBackend().Permission() }

func (s *darwinSampler) Cursor() (int, int) {
	var x, y C.int
	if C.lnk_cursor(&x, &y) == 0 {
		return 0, 0
	}
	return int(x), int(y)
}

func (s *darwinSampler) Button(btn int) bool {
	right := C.int(0)
	if btn == 1 {
		right = 1
	}
	return C.lnk_mouse_down(right) != 0
}

func (s *darwinSampler) KeyState(code int) bool {
	if _, ok := darwinKeyNames[code]; !ok {
		return false
	}
	return C.lnk_key_down(C.int(code)) != 0
}

func (s *darwinSampler) KeyName(code int) (string, bool) {
	name, ok := darwinKeyNames[code]
	return name, ok
}
