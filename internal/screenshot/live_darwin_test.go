//go:build darwin

package screenshot

import (
	"errors"
	"os"
	"testing"
)

// TestLivePermissionAndCapture 真机自检：只有设了 LANLINK_LIVE_SCREENSHOT=1 才跑
// （默认跳过，单元测试不碰真实截屏与系统授权）。
//
// 用途：在没勾选「屏幕录制」的机器上，这里应拿到 ErrPermissionDenied 或
// ErrBlackFrame，而不是一张黑图当成功 —— 这条只能人工在真机上看。
func TestLivePermissionAndCapture(t *testing.T) {
	if os.Getenv("LANLINK_LIVE_SCREENSHOT") != "1" {
		t.Skip("设置 LANLINK_LIVE_SCREENSHOT=1 才跑真机截屏")
	}
	s := New(Options{Dir: func() string { return t.TempDir() }})
	granted, err := s.PermissionStatus()
	t.Logf("PermissionStatus = %v, %v", granted, err)

	ds, err := s.Displays()
	if err != nil {
		t.Logf("Displays 错误：%v", err)
		return
	}
	for _, d := range ds {
		t.Logf("显示器 %+v", d)
	}
	img, err := s.Capture(ds[0].ID)
	if err != nil {
		if errors.Is(err, ErrPermissionDenied) || errors.Is(err, ErrBlackFrame) {
			t.Logf("按预期报权限/黑帧：%v", err)
			return
		}
		t.Fatalf("Capture 失败：%v", err)
	}
	t.Logf("截屏成功：%s %dx%d %d 字节 → %s", img.Format, img.Width, img.Height, img.Size, img.Path)
}
