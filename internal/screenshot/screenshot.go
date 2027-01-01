// Package screenshot 截屏。
//
// 平台差异（枚举显示器、抓像素、权限检测）收在 backend_*.go；
// 本文件负责：格式固定 png（不再读 settings.screenshotFormat）、权限不足时的明确报错、
// 全黑帧检测、编码与原子落盘。
//
// 口径：截屏不弹确认框，能不能截由本机 settings.opPermission 决定（在调用侧判断）。
package screenshot

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/png"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/settings"
)

// 错误码统一走 err.<域>.<名字>，前端按前缀识别。
var (
	// ErrPermissionDenied 缺少屏幕录制权限（或系统拒绝了截屏）。
	ErrPermissionDenied = errors.New("err.screenshot.permissionDenied")
	// ErrBlackFrame 抓到的画面全黑：拿不到屏幕内容时系统给的就是全零像素，
	// 不能当成一张正常的截图返回。
	ErrBlackFrame = errors.New("err.screenshot.blackFrame")
	// ErrDisplayNotFound 显示器不存在（或没有可用显示器）。
	ErrDisplayNotFound = errors.New("err.screenshot.displayNotFound")
	// ErrCaptureFailed 取图失败。
	ErrCaptureFailed = errors.New("err.screenshot.captureFailed")
	// ErrSaveFailed 保存截图失败。
	ErrSaveFailed = errors.New("err.screenshot.saveFailed")
	// ErrUnsupported 当前平台不支持截屏。
	ErrUnsupported = errors.New("err.screenshot.unsupported")
	// ErrDisabled 本机设置里关掉了「允许截取本机屏幕」(allowScreenCapture)。
	// 本机总闸，关掉后任何对端都不再能取本机屏幕。
	ErrDisabled = errors.New("err.screenshot.disabled")
)

// PermissionHint 权限不足时给用户的指引（照抄到错误文案里）。
const PermissionHint = "请到 系统设置 → 隐私与安全性 → 屏幕录制 里勾选 LanLink，然后重新启动应用"

// errPermissionDenied 带上指引文案的权限错误。文本里含 err.screenshot.permissionDenied
// 与 PermissionHint，前端按错误前缀识别、用户按后半句操作。
func errPermissionDenied() error {
	return fmt.Errorf("%w：%s", ErrPermissionDenied, PermissionHint)
}

// Display 一台显示器。
type Display struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Primary bool    `json:"primary"`
	Scale   float64 `json:"scale"`
}

// Image 一次截屏的结果：编码后的字节 + 落盘位置。
type Image struct {
	DisplayID string    `json:"displayId"`
	Format    string    `json:"format"`
	Width     int       `json:"width"`
	Height    int       `json:"height"`
	Size      int       `json:"size"`
	Path      string    `json:"path"`
	CreatedAt time.Time `json:"createdAt"`
	// Data 编码后的 PNG / JPEG 字节（不进 JSON，体积大）。
	Data []byte `json:"-"`
}

// Backend 平台后端：枚举显示器、抓原始像素、查权限。
// 单测注入假实现，不真的截屏、不碰系统授权。
type Backend interface {
	Displays() ([]Display, error)
	Grab(displayID string) (*image.RGBA, error)
	Permission() (bool, error)
}

// Options 构造参数（都可空，空则用默认实现）。
type Options struct {
	// Settings 本机设置存储：决定保存目录与格式。nil = 用默认值。
	Settings *settings.Store
	// Backend 平台后端；nil = 当前平台实现。
	Backend Backend
	// Dir 覆盖保存目录（返回绝对路径）；nil = 取 settings.screenshotDir 展开。
	Dir func() string
	// Now 时钟（测试注入）。
	Now func() time.Time
	// Logger 日志器；nil = slog.Default()。
	Logger *slog.Logger
}

// Service 截屏服务。
type Service struct {
	st     *settings.Store
	be     Backend
	dirFn  func() string
	now    func() time.Time
	log    *slog.Logger
	rename func(oldpath, newpath string) error

	// mu 串行化「判重名 + 写临时文件 + 改名」，避免同一秒两次截屏撞名。
	mu sync.Mutex
}

// New 构造服务。
func New(opts Options) *Service {
	s := &Service{
		st:     opts.Settings,
		be:     opts.Backend,
		dirFn:  opts.Dir,
		now:    opts.Now,
		log:    opts.Logger,
		rename: os.Rename,
	}
	if s.be == nil {
		s.be = platformBackend()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.Default()
	}
	return s
}

// Displays 列出所有显示器。
func (s *Service) Displays() ([]Display, error) {
	ds, err := s.be.Displays()
	if err != nil {
		return nil, err
	}
	if len(ds) == 0 {
		return nil, fmt.Errorf("%w：没有可用显示器", ErrDisplayNotFound)
	}
	return ds, nil
}

// CaptureAllowed 本机设置里的「允许截取本机屏幕」开关（allowScreenCapture）。
// 默认开：设置不可用 / 读不到时按允许处理（与默认值一致）。
func (s *Service) CaptureAllowed() bool {
	if s == nil || s.st == nil {
		return true
	}
	v, err := s.st.Get()
	if err != nil {
		return true
	}
	return v.AllowScreenCapture
}

// PermissionStatus 屏幕录制（截屏）权限是否已授予。
// 只查状态、不弹系统授权框；供后续 MCP 的 permission.status 用。
func (s *Service) PermissionStatus() (bool, error) {
	return s.be.Permission()
}

// Capture 截取指定显示器并保存，返回编码后的字节与落盘路径。
// 权限不足 / 抓到全黑画面一律返回明确错误，不返回一张黑图当成功。
func (s *Service) Capture(displayID string) (Image, error) {
	displayID = strings.TrimSpace(displayID)
	if displayID == "" {
		return Image{}, fmt.Errorf("%w：未指定显示器 ID", ErrDisplayNotFound)
	}

	granted, err := s.be.Permission()
	if err != nil {
		return Image{}, fmt.Errorf("%w：%v", ErrCaptureFailed, err)
	}
	if !granted {
		s.log.Warn("截屏权限不足", "display", displayID)
		return Image{}, errPermissionDenied()
	}

	raw, err := s.be.Grab(displayID)
	if err != nil {
		return Image{}, err
	}
	if raw == nil {
		return Image{}, fmt.Errorf("%w：后端未返回图像", ErrCaptureFailed)
	}
	// 缺少屏幕录制权限时系统给的是全零（全黑）像素，不能当成功返回。
	if isAllBlack(raw) {
		s.log.Warn("截到全黑画面，按失败处理", "display", displayID, "size", raw.Bounds().Size().String())
		return Image{}, fmt.Errorf("%w：截取到全黑画面，可能缺少屏幕录制权限（%s），或屏幕休眠 / 锁屏", ErrBlackFrame, PermissionHint)
	}

	dir, format := s.effective()
	data, err := encode(raw, format)
	if err != nil {
		return Image{}, err
	}
	now := s.now()
	path, err := s.save(dir, fileName(now, format), data)
	if err != nil {
		return Image{}, err
	}
	return Image{
		DisplayID: displayID,
		Format:    format,
		Width:     raw.Bounds().Dx(),
		Height:    raw.Bounds().Dy(),
		Size:      len(data),
		Path:      path,
		CreatedAt: now,
		Data:      data,
	}, nil
}

// CaptureAll 截取所有显示器；某块失败不影响其它，返回已成功的与第一个错误。
func (s *Service) CaptureAll() ([]Image, error) {
	ds, err := s.Displays()
	if err != nil {
		return nil, err
	}
	out := make([]Image, 0, len(ds))
	var firstErr error
	for _, d := range ds {
		img, err := s.Capture(d.ID)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			s.log.Warn("截取显示器失败", "display", d.ID, "err", err)
			continue
		}
		out = append(out, img)
	}
	if len(out) == 0 && firstErr != nil {
		return nil, firstErr
	}
	return out, firstErr
}

// effective 解析保存目录与格式：目录取自 settings，格式固定 png。
func (s *Service) effective() (dir, format string) {
	def := settings.Default()
	dir, format = def.ScreenshotDir, settings.FixedScreenshotFormat
	if s.st != nil {
		v, err := s.st.Get()
		if err != nil {
			s.log.Warn("读本机设置失败，截屏参数用默认值", "err", err)
		} else if strings.TrimSpace(v.ScreenshotDir) != "" {
			dir = v.ScreenshotDir
		}
	}
	if s.dirFn != nil {
		dir = s.dirFn()
	}
	if dir == "" {
		dir = def.ScreenshotDir
	}
	return expandHome(dir), normalizeFormat(format)
}

// normalizeFormat 截屏格式固定 png：不再支持 jpeg，任何输入一律按 png 走
// （旧 settings.json 里的 jpeg 已在 settings.parse 归一并 warn）。
func normalizeFormat(f string) string {
	return settings.FixedScreenshotFormat
}

// expandHome 把 ~/ 相对写法展开成绝对路径；其它写法原样返回。
func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// fileName 截图文件名：Screen-YYYYMMDD-HHMMSS.png（格式已固定 png）。
func fileName(t time.Time, format string) string {
	_ = format // 格式已固定 png，这里不再分扩展名
	return "Screen-" + t.Format("20060102-150405") + ".png"
}

// encode 编码成 PNG 字节（格式已固定 png，不再有 JPEG 分支）。
func encode(img image.Image, format string) ([]byte, error) {
	_ = format
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, fmt.Errorf("%w：PNG 编码失败：%v", ErrCaptureFailed, err)
	}
	return buf.Bytes(), nil
}

// isAllBlack 是否所有像素都是黑色（拿不到屏幕内容时系统给全零像素）。
func isAllBlack(img *image.RGBA) bool {
	if img == nil || len(img.Pix) == 0 {
		return true
	}
	for i := 0; i+3 < len(img.Pix); i += 4 {
		if img.Pix[i] != 0 || img.Pix[i+1] != 0 || img.Pix[i+2] != 0 {
			return false
		}
	}
	return true
}

// save 原子落盘：同目录写临时文件 → fsync → rename；中途失败删掉临时文件。
// 同名已存在时自动加序号，不覆盖已有截图。
func (s *Service) save(dir, name string, data []byte) (string, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("%w：创建目录失败：%v", ErrSaveFailed, err)
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	final := uniqueName(dir, name)
	tmp, err := os.CreateTemp(dir, ".screen-*.tmp")
	if err != nil {
		return "", fmt.Errorf("%w：创建临时文件失败：%v", ErrSaveFailed, err)
	}
	tmpName := tmp.Name()
	drop := func() { _ = os.Remove(tmpName) }

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		drop()
		return "", fmt.Errorf("%w：设置文件权限失败：%v", ErrSaveFailed, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		drop()
		return "", fmt.Errorf("%w：写入失败：%v", ErrSaveFailed, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		drop()
		return "", fmt.Errorf("%w：落盘失败：%v", ErrSaveFailed, err)
	}
	if err := tmp.Close(); err != nil {
		drop()
		return "", fmt.Errorf("%w：关闭文件失败：%v", ErrSaveFailed, err)
	}
	if err := s.rename(tmpName, final); err != nil {
		drop()
		return "", fmt.Errorf("%w：改名失败：%v", ErrSaveFailed, err)
	}
	return final, nil
}

// uniqueName 文件名已存在时追加序号：Screen-....png → Screen-... (1).png。
func uniqueName(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	cand := filepath.Join(dir, name)
	for i := 1; i <= 10000; i++ {
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
		cand = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, time.Now().UnixNano(), ext))
}
