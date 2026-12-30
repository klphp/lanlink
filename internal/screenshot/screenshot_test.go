package screenshot

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/settings"
)

// fakeBackend 假后端：不出图、不碰系统授权。
type fakeBackend struct {
	displays []Display
	imgs     map[string]*image.RGBA
	granted  bool
	permErr  error
	grabErr  error
}

func (f *fakeBackend) Displays() ([]Display, error) { return f.displays, nil }

func (f *fakeBackend) Grab(id string) (*image.RGBA, error) {
	if f.grabErr != nil {
		return nil, f.grabErr
	}
	img, ok := f.imgs[id]
	if !ok {
		return nil, ErrDisplayNotFound
	}
	return img, nil
}

func (f *fakeBackend) Permission() (bool, error) { return f.granted, f.permErr }

// solid 生成一张有颜色的图（非全黑）。
func solid(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	return img
}

func fixedNow() time.Time {
	return time.Date(2025, 3, 7, 9, 5, 3, 0, time.Local)
}

func newTestService(t *testing.T, be Backend, dir string, st *settings.Store) *Service {
	t.Helper()
	return New(Options{
		Settings: st,
		Backend:  be,
		Dir:      func() string { return dir },
		Now:      fixedNow,
	})
}

func TestDisplaysListAndEmpty(t *testing.T) {
	be := &fakeBackend{displays: []Display{
		{ID: "1", Name: "Built-in", Width: 2560, Height: 1600, Primary: true, Scale: 2},
		{ID: "2", Name: "External", Width: 3840, Height: 2160, Primary: false, Scale: 1},
	}}
	s := newTestService(t, be, t.TempDir(), nil)
	got, err := s.Displays()
	if err != nil {
		t.Fatalf("Displays: %v", err)
	}
	if len(got) != 2 || got[0].ID != "1" || !got[0].Primary || got[1].Scale != 1 {
		t.Fatalf("显示器列表不符：%+v", got)
	}

	empty := newTestService(t, &fakeBackend{}, t.TempDir(), nil)
	if _, err := empty.Displays(); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("空显示器应报 ErrDisplayNotFound，实际 %v", err)
	}
}

func TestPermissionStatus(t *testing.T) {
	for _, granted := range []bool{true, false} {
		s := New(Options{Backend: &fakeBackend{granted: granted}, Dir: t.TempDir})
		ok, err := s.PermissionStatus()
		if err != nil || ok != granted {
			t.Fatalf("PermissionStatus = %v, %v；want %v, nil", ok, err, granted)
		}
	}
	// 权限查询出错时原样带回，不静默当 false。
	boom := errors.New("查询失败")
	s := New(Options{Backend: &fakeBackend{permErr: boom}, Dir: t.TempDir})
	if _, err := s.PermissionStatus(); !errors.Is(err, boom) {
		t.Fatalf("权限查询错误应原样返回，实际 %v", err)
	}
}

func TestCapturePermissionDenied(t *testing.T) {
	dir := t.TempDir()
	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 10, Height: 10, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": solid(10, 10, color.RGBA{10, 20, 30, 255})},
		granted:  false,
	}
	s := newTestService(t, be, dir, nil)
	_, err := s.Capture("1")
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("未授权应返回 ErrPermissionDenied，实际 %v", err)
	}
	// 文案要带明确指引，不能只说一句「失败」。
	for _, want := range []string{"err.screenshot.permissionDenied", "屏幕录制", "系统设置"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("错误文案缺少 %q：%s", want, err.Error())
		}
	}
	// 绝不能悄悄落盘一张图。
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("权限不足时不应写文件，实际 %d 个", len(entries))
	}
}

func TestCaptureBlackFrameRejected(t *testing.T) {
	dir := t.TempDir()
	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 8, Height: 8, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": image.NewRGBA(image.Rect(0, 0, 8, 8))},
		granted:  true,
	}
	s := newTestService(t, be, dir, nil)
	_, err := s.Capture("1")
	if !errors.Is(err, ErrBlackFrame) {
		t.Fatalf("全黑画面应报 ErrBlackFrame，实际 %v", err)
	}
	if !strings.Contains(err.Error(), "屏幕录制") {
		t.Errorf("全黑错误应提示屏幕录制权限：%s", err.Error())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("全黑画面不应落盘，实际 %d 个文件", len(entries))
	}
}

func TestCaptureWritesPNG(t *testing.T) {
	dir := t.TempDir()
	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 4, Height: 3, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": solid(4, 3, color.RGBA{200, 100, 50, 255})},
		granted:  true,
	}
	s := newTestService(t, be, dir, nil)
	img, err := s.Capture("1")
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if img.Format != settings.FormatPNG {
		t.Fatalf("默认格式应为 png，实际 %q", img.Format)
	}
	if want := "Screen-20250307-090503.png"; filepath.Base(img.Path) != want {
		t.Fatalf("文件名应为 %s，实际 %s", want, filepath.Base(img.Path))
	}
	if filepath.Dir(img.Path) != dir {
		t.Fatalf("落盘目录应在临时目录 %s，实际 %s", dir, img.Path)
	}
	data, err := os.ReadFile(img.Path)
	if err != nil {
		t.Fatalf("读回落盘文件：%v", err)
	}
	if !bytes.Equal(data, img.Data) {
		t.Fatalf("落盘内容与返回字节不一致")
	}
	dec, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("落盘文件不是合法 PNG：%v", err)
	}
	if dec.Bounds().Dx() != 4 || dec.Bounds().Dy() != 3 {
		t.Fatalf("尺寸不符：%v", dec.Bounds())
	}
	// 权限 0600。
	if fi, err := os.Stat(img.Path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("文件权限应为 0600，实际 %v (%v)", fi.Mode().Perm(), err)
	}
}

func TestCaptureNameCollisionAddsSuffix(t *testing.T) {
	dir := t.TempDir()
	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 2, Height: 2, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": solid(2, 2, color.RGBA{1, 2, 3, 255})},
		granted:  true,
	}
	s := newTestService(t, be, dir, nil)
	first, err := s.Capture("1")
	if err != nil {
		t.Fatalf("第一次：%v", err)
	}
	second, err := s.Capture("1")
	if err != nil {
		t.Fatalf("第二次：%v", err)
	}
	if filepath.Base(first.Path) != "Screen-20250307-090503.png" {
		t.Fatalf("第一个文件名不符：%s", first.Path)
	}
	if filepath.Base(second.Path) != "Screen-20250307-090503 (1).png" {
		t.Fatalf("重名应加序号，实际 %s", filepath.Base(second.Path))
	}
	if second.Path == first.Path {
		t.Fatalf("重名不得覆盖已有文件")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 2 {
		t.Fatalf("应有 2 个文件，实际 %d 个", len(entries))
	}
}

func TestCaptureJPEGFormatFromSettings(t *testing.T) {
	dir := t.TempDir()
	st, err := settings.New(t.TempDir())
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	v := settings.Default()
	v.ScreenshotDir = "~/Pictures/LanLink"
	v.ScreenshotFormat = settings.FormatJPEG
	if err := st.Set(v); err != nil {
		t.Fatalf("settings.Set: %v", err)
	}

	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 4, Height: 4, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": solid(4, 4, color.RGBA{9, 9, 9, 255})},
		granted:  true,
	}
	// 不传 Dir：走 settings 的 screenshotDir（展开 ~ 后落到临时目录外，
	// 这里改成显式注入的临时目录，只验证格式与扩展名来自 settings）。
	s := New(Options{Settings: st, Backend: be, Now: fixedNow})
	dirFn, format := s.effective()
	_ = dirFn
	if format != settings.FormatJPEG {
		t.Fatalf("格式应取自 settings（jpeg），实际 %q", format)
	}
	if !strings.HasSuffix(dirFn, filepath.Join("Pictures", "LanLink")) {
		t.Fatalf("目录应取自 settings（~/Pictures/LanLink），实际 %s", dirFn)
	}

	// 真正落盘用临时目录，验证 JPEG 扩展名与可解码。
	s2 := newTestService(t, be, dir, st)
	img, err := s2.Capture("1")
	if err != nil {
		t.Fatalf("Capture: %v", err)
	}
	if img.Format != settings.FormatJPEG {
		t.Fatalf("格式应为 jpeg，实际 %q", img.Format)
	}
	if want := "Screen-20250307-090503.jpg"; filepath.Base(img.Path) != want {
		t.Fatalf("JPEG 文件名应为 %s，实际 %s", want, filepath.Base(img.Path))
	}
	if _, err := jpeg.Decode(bytes.NewReader(img.Data)); err != nil {
		t.Fatalf("返回字节不是合法 JPEG：%v", err)
	}
}

func TestNormalizeFormatAndFileName(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"png", settings.FormatPNG},
		{"jpeg", settings.FormatJPEG},
		{"JPEG", settings.FormatJPEG},
		{" jpeg ", settings.FormatJPEG},
		{"webp", settings.FormatPNG},
		{"", settings.FormatPNG},
	}
	for _, c := range cases {
		if got := normalizeFormat(c.in); got != c.want {
			t.Errorf("normalizeFormat(%q) = %q，want %q", c.in, got, c.want)
		}
	}
	if got := fileName(fixedNow(), settings.FormatPNG); got != "Screen-20250307-090503.png" {
		t.Errorf("PNG 文件名不符：%s", got)
	}
	if got := fileName(fixedNow(), settings.FormatJPEG); got != "Screen-20250307-090503.jpg" {
		t.Errorf("JPEG 文件名不符：%s", got)
	}
}

func TestAtomicWriteLeavesNoTempOnFailure(t *testing.T) {
	dir := t.TempDir()
	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 2, Height: 2, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": solid(2, 2, color.RGBA{5, 5, 5, 255})},
		granted:  true,
	}
	s := newTestService(t, be, dir, nil)
	boom := errors.New("模拟改名失败")
	s.rename = func(string, string) error { return boom }

	_, err := s.Capture("1")
	if !errors.Is(err, ErrSaveFailed) {
		t.Fatalf("改名失败应报 ErrSaveFailed，实际 %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("失败后不应留临时文件或半成品，实际：%v", names)
	}
}

func TestIsAllBlack(t *testing.T) {
	if !isAllBlack(nil) || !isAllBlack(image.NewRGBA(image.Rect(0, 0, 4, 4))) {
		t.Error("全零像素应判为全黑")
	}
	img := image.NewRGBA(image.Rect(0, 0, 4, 4))
	img.SetRGBA(2, 2, color.RGBA{1, 0, 0, 255})
	if isAllBlack(img) {
		t.Error("有非黑像素不应判为全黑")
	}
}

func TestCaptureAllPartialFailure(t *testing.T) {
	dir := t.TempDir()
	be := &fakeBackend{
		displays: []Display{
			{ID: "1", Width: 2, Height: 2, Primary: true},
			{ID: "2", Width: 2, Height: 2},
		},
		imgs: map[string]*image.RGBA{
			"1": solid(2, 2, color.RGBA{8, 8, 8, 255}),
			// 2 号显示器抓图报错
		},
		granted: true,
	}
	s := newTestService(t, be, dir, nil)
	imgs, err := s.CaptureAll()
	if err == nil {
		t.Fatal("有一块失败时应回带错误")
	}
	if len(imgs) != 1 || imgs[0].DisplayID != "1" {
		t.Fatalf("应保留已成功的那一块，实际 %+v", imgs)
	}
}

func TestCaptureUnknownDisplay(t *testing.T) {
	be := &fakeBackend{
		displays: []Display{{ID: "1", Width: 2, Height: 2, Primary: true}},
		imgs:     map[string]*image.RGBA{"1": solid(2, 2, color.RGBA{1, 1, 1, 255})},
		granted:  true,
	}
	s := newTestService(t, be, t.TempDir(), nil)
	if _, err := s.Capture("99"); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("未知显示器应报 ErrDisplayNotFound，实际 %v", err)
	}
	if _, err := s.Capture("  "); !errors.Is(err, ErrDisplayNotFound) {
		t.Fatalf("空显示器 ID 应报 ErrDisplayNotFound，实际 %v", err)
	}
}
