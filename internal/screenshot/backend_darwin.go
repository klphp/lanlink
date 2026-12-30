//go:build darwin

package screenshot

/*
#cgo LDFLAGS: -framework CoreGraphics -framework CoreFoundation
#include <CoreGraphics/CoreGraphics.h>
#include <stdlib.h>

typedef struct {
	uint32_t id;
	int main;
	double x, y, w, h;
	double pw, ph;   // 像素宽高（mode）
} lnk_display;

// 枚举活动显示器。返回条数，*out 由调用方 free。
static int lnk_list_displays(lnk_display **out) {
	uint32_t count = 0;
	if (CGGetActiveDisplayList(0, NULL, &count) != kCGErrorSuccess || count == 0) {
		*out = NULL;
		return 0;
	}
	if (count > 32) count = 32;
	CGDirectDisplayID ids[32];
	if (CGGetActiveDisplayList(count, ids, &count) != kCGErrorSuccess) {
		*out = NULL;
		return 0;
	}
	lnk_display *arr = (lnk_display *)calloc(count, sizeof(lnk_display));
	for (uint32_t i = 0; i < count; i++) {
		CGRect b = CGDisplayBounds(ids[i]);
		arr[i].id = ids[i];
		arr[i].main = CGDisplayIsMain(ids[i]) ? 1 : 0;
		arr[i].x = b.origin.x;
		arr[i].y = b.origin.y;
		arr[i].w = b.size.width;
		arr[i].h = b.size.height;
		arr[i].pw = arr[i].w;
		arr[i].ph = arr[i].h;
		CGDisplayModeRef mode = CGDisplayCopyDisplayMode(ids[i]);
		if (mode) {
			arr[i].pw = CGDisplayModeGetPixelWidth(mode);
			arr[i].ph = CGDisplayModeGetPixelHeight(mode);
			CGDisplayModeRelease(mode);
		}
	}
	*out = arr;
	return (int)count;
}

static int lnk_has_permission(void) {
	return CGPreflightScreenCaptureAccess() ? 1 : 0;
}
*/
import "C"

import (
	"fmt"
	"image"
	"sort"
	"unsafe"
)

// darwinBackend 基于 CoreGraphics（枚举 + 权限）与截图库（取像素）。
type darwinBackend struct{}

func platformBackend() Backend { return darwinBackend{} }

// displaysRaw 枚举活动显示器，主屏排第一（截图库的 0 号就是主屏），
// 其余按 CG 列表顺序 —— 这个顺序与截图库的 GetDisplayBounds(index) 下标一一对应。
func (darwinBackend) displaysRaw() []Display {
	var arr *C.lnk_display
	n := int(C.lnk_list_displays(&arr))
	if n <= 0 || arr == nil {
		return nil
	}
	defer C.free(unsafe.Pointer(arr))

	items := unsafe.Slice(arr, n)
	out := make([]Display, 0, n)
	for _, d := range items {
		w := int(d.w)
		scale := 1.0
		if w > 0 && d.pw > 0 {
			scale = float64(d.pw) / float64(w)
		}
		id := uint32(d.id)
		out = append(out, Display{
			ID:      fmt.Sprintf("%d", id),
			Name:    fmt.Sprintf("Display %d", id),
			Width:   int(d.pw),
			Height:  int(d.ph),
			Primary: d.main != 0,
			Scale:   scale,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Primary && !out[j].Primary })
	return out
}

// Displays 枚举显示器。
func (b darwinBackend) Displays() ([]Display, error) {
	return b.displaysRaw(), nil
}

// Grab 按显示器 ID 抓像素：ID 是 CGDirectDisplayID，先找到它在列表里的下标，
// 再交给截图库的 CaptureDisplay（两者枚举顺序一致）。
func (b darwinBackend) Grab(displayID string) (*image.RGBA, error) {
	ds := b.displaysRaw()
	for i, d := range ds {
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

// Permission 是否已授予屏幕录制权限（CGPreflightScreenCaptureAccess，
// 只查状态、不弹系统授权框）。
func (darwinBackend) Permission() (bool, error) {
	return C.lnk_has_permission() == 1, nil
}
