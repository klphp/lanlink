//go:build darwin

package uiapi

/*
#cgo LDFLAGS: -framework ApplicationServices -framework CoreFoundation -framework CoreGraphics
#include <ApplicationServices/ApplicationServices.h>
#include <CoreFoundation/CoreFoundation.h>
#include <CoreGraphics/CoreGraphics.h>
#include <stdlib.h>
#include <string.h>

static int lnk_ax_trusted(void) { return AXIsProcessTrusted() ? 1 : 0; }

static void *lnk_ax_app(int pid) {
	return (void *)AXUIElementCreateApplication((pid_t)pid);
}

// lnk_ax_copy 取一个属性值（已 retain，调用方用 lnk_cf_release 释放）。失败返回 NULL。
static void *lnk_ax_copy(void *el, const char *attr) {
	if (!el) return NULL;
	CFStringRef a = CFStringCreateWithCString(NULL, attr, kCFStringEncodingUTF8);
	if (!a) return NULL;
	CFTypeRef v = NULL;
	AXError e = AXUIElementCopyAttributeValue((AXUIElementRef)el, a, &v);
	CFRelease(a);
	if (e != kAXErrorSuccess) return NULL;
	return (void *)v;
}

static int lnk_cf_is_array(void *cf) { return cf && CFGetTypeID((CFTypeRef)cf) == CFArrayGetTypeID(); }

// lnk_cf_to_string 把 CFString / CFNumber / CFBoolean 转成 malloc 的 UTF-8（调用方 free）。
// 其它类型返回 NULL。
static char *lnk_cf_to_string(void *cf) {
	if (!cf) return NULL;
	CFTypeRef t = (CFTypeRef)cf;
	CFStringRef s = NULL;
	CFTypeID id = CFGetTypeID(t);
	if (id == CFStringGetTypeID()) {
		s = (CFStringRef)CFRetain(t);
	} else if (id == CFNumberGetTypeID()) {
		double d = 0;
		CFNumberGetValue((CFNumberRef)t, kCFNumberDoubleType, &d);
		s = CFStringCreateWithFormat(NULL, NULL, CFSTR("%g"), d);
	} else if (id == CFBooleanGetTypeID()) {
		s = CFStringCreateCopy(NULL, CFBooleanGetValue((CFBooleanRef)t) ? CFSTR("true") : CFSTR("false"));
	} else {
		return NULL;
	}
	if (!s) return NULL;
	CFIndex max = CFStringGetMaximumSizeForEncoding(CFStringGetLength(s), kCFStringEncodingUTF8) + 1;
	char *buf = (char *)calloc((size_t)max + 1, 1);
	if (!buf) { CFRelease(s); return NULL; }
	if (!CFStringGetCString(s, buf, max + 1, kCFStringEncodingUTF8)) { free(buf); buf = NULL; }
	CFRelease(s);
	return buf;
}

static long lnk_cf_array_count(void *cf) {
	return lnk_cf_is_array(cf) ? (long)CFArrayGetCount((CFArrayRef)cf) : 0;
}

// lnk_cf_array_get 取数组元素（不 retain：数组还活着时元素有效）。
static void *lnk_cf_array_get(void *cf, long i) {
	if (!lnk_cf_is_array(cf)) return NULL;
	CFIndex n = CFArrayGetCount((CFArrayRef)cf);
	if (i < 0 || i >= n) return NULL;
	return (void *)CFArrayGetValueAtIndex((CFArrayRef)cf, i);
}

static void lnk_cf_release(void *cf) { if (cf) CFRelease((CFTypeRef)cf); }

// lnk_ax_pos / lnk_ax_size 取 AXPosition / AXSize（AXValue 包着的 CGPoint / CGSize）。
static int lnk_ax_pos(void *el, double *x, double *y) {
	if (!el) return 0;
	CFTypeRef v = NULL;
	if (AXUIElementCopyAttributeValue((AXUIElementRef)el, kAXPositionAttribute, &v) != kAXErrorSuccess || !v) return 0;
	CGPoint p; int ok = 0;
	if (CFGetTypeID(v) == AXValueGetTypeID() && AXValueGetValue((AXValueRef)v, kAXValueCGPointType, &p)) {
		*x = p.x; *y = p.y; ok = 1;
	}
	CFRelease(v);
	return ok;
}

static int lnk_ax_size(void *el, double *w, double *h) {
	if (!el) return 0;
	CFTypeRef v = NULL;
	if (AXUIElementCopyAttributeValue((AXUIElementRef)el, kAXSizeAttribute, &v) != kAXErrorSuccess || !v) return 0;
	CGSize s; int ok = 0;
	if (CFGetTypeID(v) == AXValueGetTypeID() && AXValueGetValue((AXValueRef)v, kAXValueCGSizeType, &s)) {
		*w = s.width; *h = s.height; ok = 1;
	}
	CFRelease(v);
	return ok;
}

// lnk_focused_pid 当前获得键盘焦点的应用 pid（拿不到返回 0）。
static int lnk_focused_pid(void) {
	AXUIElementRef sys = AXUIElementCreateSystemWide();
	if (!sys) return 0;
	CFTypeRef v = NULL;
	pid_t pid = 0;
	if (AXUIElementCopyAttributeValue(sys, kAXFocusedApplicationAttribute, &v) == kAXErrorSuccess && v) {
		if (CFGetTypeID(v) == AXUIElementGetTypeID()) AXUIElementGetPid((AXUIElementRef)v, &pid);
		CFRelease(v);
	}
	CFRelease(sys);
	return (int)pid;
}

typedef struct {
	unsigned int wid;
	int pid;
	double x, y, w, h;
	char *title;
	char *owner;
} lnk_win;

// lnk_windows 用 CGWindowListCopyWindowInfo 取屏幕上的普通窗口（按前后台顺序）。
// 返回条数，*out 由 lnk_free_windows 释放。
static int lnk_windows(lnk_win **out) {
	*out = NULL;
	CFArrayRef arr = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
	if (!arr) return 0;
	CFIndex n = CFArrayGetCount(arr);
	lnk_win *list = (lnk_win *)calloc((size_t)(n > 0 ? n : 1), sizeof(lnk_win));
	if (!list) { CFRelease(arr); return 0; }
	int k = 0;
	for (CFIndex i = 0; i < n; i++) {
		CFDictionaryRef d = (CFDictionaryRef)CFArrayGetValueAtIndex(arr, i);
		if (!d) continue;
		int layer = 0;
		CFNumberRef lref = (CFNumberRef)CFDictionaryGetValue(d, kCGWindowLayer);
		if (lref) CFNumberGetValue(lref, kCFNumberIntType, &layer);
		if (layer != 0) continue; // 只要普通窗口（排除状态栏 / 浮层）
		CGRect r = CGRectZero;
		CFDictionaryRef bref = (CFDictionaryRef)CFDictionaryGetValue(d, kCGWindowBounds);
		if (bref) CGRectMakeWithDictionaryRepresentation(bref, &r);
		if (r.size.width < 1 || r.size.height < 1) continue;
		lnk_win w;
		memset(&w, 0, sizeof(w));
		CFNumberRef pidref = (CFNumberRef)CFDictionaryGetValue(d, kCGWindowOwnerPID);
		if (pidref) CFNumberGetValue(pidref, kCFNumberIntType, &w.pid);
		CFNumberRef widref = (CFNumberRef)CFDictionaryGetValue(d, kCGWindowNumber);
		if (widref) CFNumberGetValue(widref, kCFNumberSInt32Type, &w.wid);
		w.x = r.origin.x; w.y = r.origin.y; w.w = r.size.width; w.h = r.size.height;
		w.title = lnk_cf_to_string((void *)CFDictionaryGetValue(d, kCGWindowName));
		w.owner = lnk_cf_to_string((void *)CFDictionaryGetValue(d, kCGWindowOwnerName));
		list[k++] = w;
	}
	CFRelease(arr);
	*out = list;
	return k;
}

static char *lnk_win_title(lnk_win *l, int i) { return l[i].title; }
static char *lnk_win_owner(lnk_win *l, int i) { return l[i].owner; }

static void lnk_free_windows(lnk_win *l, int n) {
	if (!l) return;
	for (int i = 0; i < n; i++) { free(l[i].title); free(l[i].owner); }
	free(l);
}
*/
import "C"

import (
	"fmt"
	"strconv"
	"strings"
	"unsafe"
)

// hardCapNodes 单次遍历的节点硬上限：防止病态应用（超深 / 环状 AX 树）把调用方拖死。
// 到上限后不再展开子节点（total 会小于真实值，属于已知限制）。
const hardCapNodes = 20000

type darwinBackend struct{}

func platformBackend() Backend { return &darwinBackend{} }

func (b *darwinBackend) Permission() (bool, error) {
	return C.lnk_ax_trusted() != 0, nil
}

func (b *darwinBackend) Windows() ([]Window, error) {
	var arr *C.lnk_win
	n := int(C.lnk_windows(&arr))
	if n <= 0 {
		return []Window{}, nil
	}
	defer C.lnk_free_windows(arr, C.int(n))
	wins := make([]Window, 0, n)
	// 切片对应 C 数组：用 unsafe.Slice 取第 i 项。
	items := unsafe.Slice(arr, n)
	focused := int(C.lnk_focused_pid())
	for i, w := range items {
		title := ""
		if p := C.lnk_win_title(arr, C.int(i)); p != nil {
			title = C.GoString(p)
		}
		owner := ""
		if p := C.lnk_win_owner(arr, C.int(i)); p != nil {
			owner = C.GoString(p)
		}
		wins = append(wins, Window{
			Title:    title,
			App:      owner,
			PID:      int(w.pid),
			X:        int(w.x),
			Y:        int(w.y),
			Width:    int(w.w),
			Height:   int(w.h),
			WindowID: strconv.FormatUint(uint64(w.wid), 10),
		})
	}
	// 前台应用的第一扇普通窗口标 Front。
	for i := range wins {
		if wins[i].PID == focused {
			wins[i].Front = true
			break
		}
	}
	return wins, nil
}

// ResolveApp 把 app（pid 字符串 / 应用名 / 空 = 前台应用）解析成 pid。
func (b *darwinBackend) ResolveApp(app string) (int, error) {
	s := strings.TrimSpace(app)
	if s == "" {
		pid := int(C.lnk_focused_pid())
		if pid <= 0 {
			return 0, fmt.Errorf("%w：拿不到前台应用（当前没有焦点窗口？）", ErrAppNotFound)
		}
		return pid, nil
	}
	if n, err := strconv.Atoi(s); err == nil && n > 0 {
		return n, nil
	}
	ws, err := b.Windows()
	if err != nil {
		return 0, err
	}
	// 先精确匹配应用名（忽略大小写），再按包含匹配；同名多 pid 取第一个（最前面的窗口）。
	low := strings.ToLower(s)
	for _, w := range ws {
		if strings.ToLower(w.App) == low && w.PID > 0 {
			return w.PID, nil
		}
	}
	for _, w := range ws {
		if strings.Contains(strings.ToLower(w.App), low) && w.PID > 0 {
			return w.PID, nil
		}
	}
	return 0, fmt.Errorf("%w：没有找到应用 %q 的窗口（可用 window.list 看已开的应用名）", ErrAppNotFound, s)
}

// axAttr 读一个 AX 属性并转成字符串；读不到返回空串。
func axAttr(el unsafe.Pointer, name string) string {
	cname := C.CString(name)
	defer C.free(unsafe.Pointer(cname))
	v := C.lnk_ax_copy(el, cname)
	if v == nil {
		return ""
	}
	defer C.lnk_cf_release(v)
	p := C.lnk_cf_to_string(v)
	if p == nil {
		return ""
	}
	defer C.free(unsafe.Pointer(p))
	return C.GoString(p)
}

func axRect(el unsafe.Pointer) (x, y, w, h int) {
	var cx, cy, cw, ch C.double
	if C.lnk_ax_pos(el, &cx, &cy) != 0 {
		x, y = int(cx), int(cy)
	}
	if C.lnk_ax_size(el, &cw, &ch) != 0 {
		w, h = int(cw), int(ch)
	}
	return
}

// Tree 递归读 pid 的 AX 树，深度上限 maxDepth（根算第 0 层）。
func (b *darwinBackend) Tree(pid int, maxDepth int) (*Node, error) {
	root := C.lnk_ax_app(C.int(pid))
	if root == nil {
		return nil, fmt.Errorf("%w：pid %d 建不出 AX 元素", ErrFailed, pid)
	}
	defer C.lnk_cf_release(root)

	visited := 0
	childAttr := C.CString("AXChildren")
	defer C.free(unsafe.Pointer(childAttr))

	var walk func(el unsafe.Pointer, depth int) *Node
	walk = func(el unsafe.Pointer, depth int) *Node {
		if el == nil || visited >= hardCapNodes {
			return nil
		}
		visited++
		n := &Node{
			Role:  axAttr(el, "AXRole"),
			Title: axAttr(el, "AXTitle"),
			Value: axAttr(el, "AXValue"),
		}
		n.X, n.Y, n.Width, n.Height = axRect(el)
		if depth >= maxDepth {
			return n
		}
		kids := C.lnk_ax_copy(el, childAttr)
		if kids == nil {
			return n
		}
		defer C.lnk_cf_release(kids)
		cnt := int(C.lnk_cf_array_count(kids))
		for i := 0; i < cnt; i++ {
			if visited >= hardCapNodes {
				break
			}
			e := C.lnk_cf_array_get(kids, C.long(i))
			if e == nil {
				continue
			}
			if ch := walk(e, depth+1); ch != nil {
				n.Children = append(n.Children, ch)
			}
		}
		return n
	}
	return walk(unsafe.Pointer(root), 0), nil
}
