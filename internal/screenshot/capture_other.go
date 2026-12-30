//go:build windows || linux || freebsd || openbsd || netbsd

package screenshot

import (
	"image"

	"github.com/kbinani/screenshot"
)

// captureDisplay 用截图库抓第 index 块显示器（index 与其 GetDisplayBounds 一致）。
func captureDisplay(index int) (*image.RGBA, error) {
	if index < 0 || index >= screenshot.NumActiveDisplays() {
		return nil, ErrDisplayNotFound
	}
	return screenshot.CaptureDisplay(index)
}
