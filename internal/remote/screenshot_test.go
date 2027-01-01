package remote

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/settings"
)

// fakeBackend 假的截屏后端：不真的截屏、不碰系统授权（测试注入）。
type fakeBackend struct {
	displays []screenshot.Display
	grab     func(id string) (*image.RGBA, error)
	perm     bool
	permErr  error
}

func (f *fakeBackend) Displays() ([]screenshot.Display, error) { return f.displays, nil }
func (f *fakeBackend) Grab(id string) (*image.RGBA, error)     { return f.grab(id) }
func (f *fakeBackend) Permission() (bool, error)               { return f.perm, f.permErr }

// okImage 一张非全黑的 8x8 图。
func okImage() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{R: 200, G: 100, B: 50, A: 255})
		}
	}
	return img
}

// blackImage 全零像素（没有屏幕录制授权时系统给的正是这个）。
func blackImage() *image.RGBA {
	return image.NewRGBA(image.Rect(0, 0, 8, 8))
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

// newTestServer 构造被截方：截屏服务用假 backend，落盘目录用 t.TempDir()。
func newTestServer(t *testing.T, be screenshot.Backend, opPerm string, states *[]bool) *Server {
	t.Helper()
	svc := screenshot.New(screenshot.Options{
		Backend: be,
		Dir:     func() string { return t.TempDir() },
		Logger:  slog.New(slog.NewTextHandler(discard{}, nil)),
	})
	var mu sync.Mutex
	return NewServer(ServerOptions{
		Service: svc,
		Name:    func() string { return "Alex-MacBook" },
		OpPerm:  func() string { return opPerm },
		OnCaptureState: func(active bool) {
			if states != nil {
				mu.Lock()
				*states = append(*states, active)
				mu.Unlock()
			}
		},
		Logger: slog.New(slog.NewTextHandler(discard{}, nil)),
	})
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// TestCaptureAllowed 允许 → 分块取回图片、内容一致，被截方状态 true→false。
func TestCaptureAllowed(t *testing.T) {
	var states []bool
	be := &fakeBackend{perm: true, grab: func(string) (*image.RGBA, error) { return okImage(), nil }}
	srv := newTestServer(t, be, "allow", &states)

	out, err := srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseBegin, DisplayID: "1"}))
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	begin, ok := out.(beginResp)
	if !ok {
		t.Fatalf("begin 返回类型 %T", out)
	}
	if begin.Size == 0 || begin.CaptureID == "" {
		t.Fatalf("begin 结果不完整: %+v", begin)
	}

	cout, err := srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseChunk, CaptureID: begin.CaptureID, Seq: 0}))
	if err != nil {
		t.Fatalf("chunk: %v", err)
	}
	cr, ok := cout.(chunkResp)
	if !ok {
		t.Fatalf("chunk 返回类型 %T", cout)
	}
	if cr.Data == "" {
		t.Fatal("chunk 数据为空")
	}

	if _, err := srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseEnd, CaptureID: begin.CaptureID})); err != nil {
		t.Fatalf("end: %v", err)
	}

	if len(states) < 2 || !states[0] || states[len(states)-1] {
		t.Fatalf("状态回调应 true→false，得到 %v", states)
	}
}

// TestCaptureDenied 操作权限=禁止 → 明确拒绝，文案带「对方设备（名称）的操作权限为禁止」。
func TestCaptureDenied(t *testing.T) {
	be := &fakeBackend{perm: true, grab: func(string) (*image.RGBA, error) { return okImage(), nil }}
	srv := newTestServer(t, be, "deny", nil)

	_, err := srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseBegin, DisplayID: "1"}))
	if err == nil {
		t.Fatal("禁止时应拒绝")
	}
	if !errors.Is(err, screenshot.ErrPermissionDenied) {
		t.Fatalf("错误码应为 err.screenshot.permissionDenied，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "操作权限为禁止") || !strings.Contains(err.Error(), "Alex-MacBook") {
		t.Fatalf("拒绝文案缺原因: %v", err)
	}
	if _, err := srv.handleDisplays(context.Background(), nil); !errors.Is(err, screenshot.ErrPermissionDenied) {
		t.Fatalf("displays 在禁止时也应被拒: %v", err)
	}
}

// TestCaptureNoPermission 本机没屏幕录制授权 → err.screenshot.permissionDenied + 指引文案。
func TestCaptureNoPermission(t *testing.T) {
	be := &fakeBackend{perm: false, grab: func(string) (*image.RGBA, error) { return okImage(), nil }}
	srv := newTestServer(t, be, "allow", nil)

	_, err := srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseBegin, DisplayID: "1"}))
	if err == nil {
		t.Fatal("未授权时应失败，不能当成功")
	}
	if !errors.Is(err, screenshot.ErrPermissionDenied) {
		t.Fatalf("错误码应为 err.screenshot.permissionDenied，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "屏幕录制") {
		t.Fatalf("缺指引文案: %v", err)
	}
}

// TestCaptureBlackFrame 全黑帧 → err.screenshot.blackFrame，不当成功。
func TestCaptureBlackFrame(t *testing.T) {
	be := &fakeBackend{perm: true, grab: func(string) (*image.RGBA, error) { return blackImage(), nil }}
	srv := newTestServer(t, be, "allow", nil)

	_, err := srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseBegin, DisplayID: "1"}))
	if err == nil {
		t.Fatal("全黑帧应被拒")
	}
	if !errors.Is(err, screenshot.ErrBlackFrame) {
		t.Fatalf("错误码应为 err.screenshot.blackFrame，得到 %v", err)
	}
}

// TestDisplaysAllowed 允许时返回显示器列表。
func TestDisplaysAllowed(t *testing.T) {
	be := &fakeBackend{perm: true, displays: []screenshot.Display{{ID: "69734406", Name: "DELL", Width: 3840, Height: 2400, Primary: true}}}
	srv := newTestServer(t, be, "allow", nil)

	out, err := srv.handleDisplays(context.Background(), nil)
	if err != nil {
		t.Fatalf("displays: %v", err)
	}
	resp, ok := out.(displaysResp)
	if !ok || len(resp.Displays) != 1 {
		t.Fatalf("显示器列表不对: %#v", out)
	}
	if resp.Displays[0].ID != "69734406" || !resp.Displays[0].Primary {
		t.Fatalf("字段不对: %+v", resp.Displays[0])
	}
}

// TestSaveToSettingsDir 发起方落盘走 settings.screenshotDir，原子写、同名加序号。
func TestSaveToSettingsDir(t *testing.T) {
	dir := t.TempDir()
	st, err := settings.New(t.TempDir())
	if err != nil {
		t.Fatalf("settings: %v", err)
	}
	c := &Client{st: st, Dir: func() string { return dir }, log: slog.New(slog.NewTextHandler(discard{}, nil)), now: time.Now}

	p1, err := c.save([]byte("hello-png"), "png")
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !strings.HasPrefix(p1, dir) || !strings.HasSuffix(p1, ".png") {
		t.Fatalf("落盘路径不对: %s", p1)
	}
	p2, err := c.save([]byte("hello-png-2"), "png")
	if err != nil {
		t.Fatalf("save 第二次: %v", err)
	}
	if p1 == p2 {
		t.Fatalf("同名应加序号，两次同路径 %s", p1)
	}
}

// TestRemoteErrorKeepsCode 对方回来的错误文本能还原成可 errors.Is 的错误码。
func TestRemoteErrorKeepsCode(t *testing.T) {
	err := remoteError("err.screenshot.permissionDenied：对方设备（X）的操作权限为禁止")
	if !errors.Is(err, screenshot.ErrPermissionDenied) {
		t.Fatalf("应保留 ErrPermissionDenied: %v", err)
	}
	if !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("应保留原因文案: %v", err)
	}
}

// TestPeerAddr 配对记录里没有地址时报明确错误，不静默。
func TestPeerAddrMissing(t *testing.T) {
	if _, err := PeerAddr(pair.Peer{ID: "dev-1"}); err == nil {
		t.Fatal("没有地址应报错")
	}
}

// ── 真实回环（同一进程两个节点，127.0.0.1 + t.TempDir()）──

type loopNode struct {
	ident *pair.Identity
	peers *pair.Peers
	srv   *pair.Server
	addr  string
	dir   string
}

func newNode(t *testing.T, name string, be screenshot.Backend, opPerm func() string) *loopNode {
	t.Helper()
	dir := t.TempDir()
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	ps, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	srv, err := pair.NewServer(ident, ps, pair.ServerOptions{Name: name, Port: -1})
	if err != nil {
		t.Fatalf("pair server: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	if be != nil {
		svc := screenshot.New(screenshot.Options{
			Backend: be,
			Dir:     func() string { return t.TempDir() },
			Logger:  slog.New(slog.NewTextHandler(discard{}, nil)),
		})
		rsrv := NewServer(ServerOptions{
			Service: svc,
			Name:    func() string { return name },
			OpPerm:  opPerm,
			Logger:  slog.New(slog.NewTextHandler(discard{}, nil)),
		})
		rsrv.Register(srv)
	}
	return &loopNode{ident: ident, peers: ps, srv: srv, addr: "127.0.0.1:" + strconv.Itoa(srv.Port()), dir: dir}
}

func (n *loopNode) peerOf(o *loopNode, name string) pair.Peer {
	return pair.Peer{ID: o.ident.ID, Name: name, PubKey: base64.StdEncoding.EncodeToString(o.ident.PublicKey), Addr: o.addr}
}

// TestLoopbackCapture 回环：未配对被拒；配对 + 允许 → 拿到图片并落盘；对方禁止 → 明确拒绝。
func TestLoopbackCapture(t *testing.T) {
	be := &fakeBackend{
		perm:     true,
		displays: []screenshot.Display{{ID: "69734406", Name: "DELL", Width: 3840, Height: 2400, Primary: true}},
		grab:     func(string) (*image.RGBA, error) { return okImage(), nil },
	}
	perm := "allow"
	b := newNode(t, "Box-B", be, func() string { return perm })
	a := newNode(t, "Box-A", nil, nil)

	outDir := t.TempDir()
	cl := &Client{ident: a.ident, Dir: func() string { return outDir }, log: slog.New(slog.NewTextHandler(discard{}, nil)), now: time.Now}

	// 未配对：调用应被拒（B 不认 A 的公钥），错误不是静默超时。
	if _, err := cl.Displays(context.Background(), a.peerOf(b, "Box-B")); err == nil {
		t.Fatal("未配对时取显示器应失败")
	}

	// 互相配对。
	if err := a.peers.Add(a.peerOf(b, "Box-B")); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerOf(a, "Box-A")); err != nil {
		t.Fatal(err)
	}
	peerB, ok := a.peers.Get(b.ident.ID)
	if !ok {
		t.Fatal("A 的记录里应有 B")
	}

	ds, err := cl.Displays(context.Background(), peerB)
	if err != nil {
		t.Fatalf("配对后取显示器失败: %v", err)
	}
	if len(ds) != 1 || ds[0].ID != "69734406" {
		t.Fatalf("显示器列表不对: %+v", ds)
	}

	path, err := cl.Capture(context.Background(), peerB, "69734406")
	if err != nil {
		t.Fatalf("截屏失败: %v", err)
	}
	if !strings.HasPrefix(path, outDir) {
		t.Fatalf("应存到本机 screenshotDir，得到 %s", path)
	}
	data, rerr := os.ReadFile(path)
	if rerr != nil || len(data) == 0 {
		t.Fatalf("落盘文件读不到或为空: %v", rerr)
	}

	// 对方操作权限=禁止 → 明确拒绝，带原因。
	perm = "deny"
	if _, err := cl.Capture(context.Background(), peerB, "69734406"); err == nil {
		t.Fatal("对方禁止时截屏应失败")
	} else if !errors.Is(err, screenshot.ErrPermissionDenied) || !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("应带 err.screenshot.permissionDenied + 原因，得到 %v", err)
	}
}

// 截图格式已固定 png：旧 settings.json 里写着 jpeg 也按 png 落 .png 文件。
func TestFormatFixedToPNGDespiteLegacySetting(t *testing.T) {
	dir := t.TempDir()
	cfg := t.TempDir()
	legacy := `{"screenshotDir":"` + dir + `","screenshotFormat":"jpeg"}`
	if err := os.WriteFile(filepath.Join(cfg, "settings.json"), []byte(legacy), 0o600); err != nil {
		t.Fatalf("写旧 settings.json: %v", err)
	}
	st, err := settings.New(cfg)
	if err != nil {
		t.Fatalf("settings: %v", err)
	}

	c := &Client{st: st, log: slog.New(slog.NewTextHandler(discard{}, nil)), now: time.Now}
	if got := c.format(); got != settings.FixedScreenshotFormat {
		t.Fatalf("截图格式应固定 %s（旧值 jpeg 也按 png），实际 %q", settings.FixedScreenshotFormat, got)
	}
	if _, format := c.dirAndFormat(); format != settings.FixedScreenshotFormat {
		t.Fatalf("dirAndFormat 的格式应固定 %s，实际 %q", settings.FixedScreenshotFormat, format)
	}
	p, err := c.save([]byte("hello-png"), c.format())
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if !strings.HasSuffix(p, ".png") {
		t.Fatalf("落盘扩展名应为 .png，实际 %s", p)
	}
}

// TestScreenCaptureDisabled 本机设置关掉「允许截取本机屏幕」后，
// screen.displays / screen.capture 都回 err.screenshot.disabled；
// 默认开着时不回归。
func TestScreenCaptureDisabled(t *testing.T) {
	dir := t.TempDir()
	st, err := settings.New(dir)
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	be := &fakeBackend{perm: true, displays: []screenshot.Display{{ID: "1", Name: "Main", Primary: true, Width: 100, Height: 100}}, grab: func(string) (*image.RGBA, error) { return okImage(), nil }}
	svc := screenshot.New(screenshot.Options{
		Settings: st,
		Backend:  be,
		Dir:      func() string { return t.TempDir() },
		Logger:   slog.New(slog.NewTextHandler(discard{}, nil)),
	})
	srv := NewServer(ServerOptions{
		Service: svc,
		Name:    func() string { return "Alex-MacBook" },
		OpPerm:  func() string { return "allow" },
		Logger:  slog.New(slog.NewTextHandler(discard{}, nil)),
	})

	// 默认开启：displays 正常返回。
	out, err := srv.handleDisplays(context.Background(), nil)
	if err != nil {
		t.Fatalf("默认开着时 displays 不该失败：%v", err)
	}
	if dr, ok := out.(displaysResp); !ok || len(dr.Displays) == 0 {
		t.Fatalf("默认开着时应列出显示器，得到 %#v", out)
	}

	// 关掉总闸。
	if _, err := st.Patch(func(cur *settings.Settings) error {
		cur.AllowScreenCapture = false
		return nil
	}); err != nil {
		t.Fatalf("Patch: %v", err)
	}

	if _, err := srv.handleDisplays(context.Background(), nil); !errors.Is(err, screenshot.ErrDisabled) {
		t.Fatalf("关闭后 displays 应回 err.screenshot.disabled，得到 %v", err)
	}
	_, err = srv.handleCapture(context.Background(), mustJSON(t, payload{Phase: phaseBegin, DisplayID: "1"}))
	if !errors.Is(err, screenshot.ErrDisabled) {
		t.Fatalf("关闭后 capture 应回 err.screenshot.disabled，得到 %v", err)
	}
}
