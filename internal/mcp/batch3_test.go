package mcp

// 第三批工具测试（batch3_test.go）：screenshot.list / screenshot.capture /
// file.send / permission.status。全部用临时目录（t.TempDir()）与假截屏后端，
// 不碰真实用户目录、不真实抓屏。

import (
	"context"
	"errors"
	"image"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/settings"
	"github.com/klphp/lanlink/internal/transfer"
)

// fakeBackend 假的截屏后端：显示器列表与权限状态由字段给定。
type fakeBackend struct {
	ds  []screenshot.Display
	img *image.RGBA
	ok  bool
	err error
}

func (f *fakeBackend) Displays() ([]screenshot.Display, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.ds, nil
}

func (f *fakeBackend) Grab(string) (*image.RGBA, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.img, nil
}

func (f *fakeBackend) Permission() (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	return f.ok, nil
}

// fakeImage 一块非全黑的 4x3 画面。
func fakeImage() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	for i := 0; i < len(img.Pix); i++ {
		img.Pix[i] = byte(i%251) + 1
	}
	return img
}

// newTestShot 本机截屏服务（假后端 + 临时保存目录）。
func newTestShot(t *testing.T, be screenshot.Backend, dir string) *screenshot.Service {
	t.Helper()
	st, err := settings.New(t.TempDir())
	if err != nil {
		t.Fatalf("settings.Open: %v", err)
	}
	return screenshot.New(screenshot.Options{
		Settings: st,
		Backend:  be,
		Dir:      func() string { return dir },
		Logger:   slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError})),
	})
}

// ── 本机路径 ─────────────────────────────────────────────────────

func TestScreenshotListLocal(t *testing.T) {
	be := &fakeBackend{ds: []screenshot.Display{
		{ID: "b", Name: "second", Width: 1920, Height: 1080, Primary: false, Scale: 1},
		{ID: "a", Name: "main", Width: 3840, Height: 2400, Primary: true, Scale: 2},
	}, ok: true}
	svc := &Service{Local: &Local{Host: "nodeA"}, Shot: newTestShot(t, be, t.TempDir())}

	out, err := svc.ScreenshotList(context.Background(), ScreenshotListIn{})
	if err != nil {
		t.Fatalf("ScreenshotList: %v", err)
	}
	if out.Host != "nodeA" {
		t.Fatalf("host 应为 nodeA，实际 %q", out.Host)
	}
	if out.At == "" {
		t.Fatal("At 不能为空")
	}
	if len(out.Displays) != 2 || out.Displays[1].ID != "a" || !out.Displays[1].Primary || out.Displays[1].Scale != 2 {
		t.Fatalf("显示器列表不对: %+v", out.Displays)
	}
}

func TestScreenshotCaptureLocalDefaultPrimary(t *testing.T) {
	be := &fakeBackend{
		ds: []screenshot.Display{
			{ID: "b", Width: 1920, Height: 1080, Primary: false, Scale: 1},
			{ID: "a", Width: 3840, Height: 2400, Primary: true, Scale: 2},
		},
		img: fakeImage(),
		ok:  true,
	}
	dir := t.TempDir()
	svc := &Service{Local: &Local{Host: "nodeA"}, Shot: newTestShot(t, be, dir)}

	out, err := svc.ScreenshotCapture(context.Background(), ScreenshotCaptureIn{})
	if err != nil {
		t.Fatalf("ScreenshotCapture: %v", err)
	}
	if out.Display != "a" {
		t.Fatalf("display 留空时应取主屏 a，实际 %q", out.Display)
	}
	if !filepath.IsAbs(out.Path) {
		t.Fatalf("返回的保存路径应是绝对路径，实际 %q", out.Path)
	}
	if out.Width != 4 || out.Height != 3 || out.Bytes <= 0 {
		t.Fatalf("宽高/字节数不对: %+v", out)
	}
	if fi, serr := os.Stat(out.Path); serr != nil || fi.Size() != int64(out.Bytes) {
		t.Fatalf("落盘文件与返回不一致: %v / %+v", serr, out)
	}
}

func TestScreenshotCaptureLocalPermissionDenied(t *testing.T) {
	be := &fakeBackend{ds: []screenshot.Display{{ID: "a", Width: 100, Height: 100, Primary: true}}, img: fakeImage(), ok: false}
	svc := &Service{Local: &Local{Host: "nodeA"}, Shot: newTestShot(t, be, t.TempDir())}

	_, err := svc.ScreenshotCapture(context.Background(), ScreenshotCaptureIn{})
	if err == nil {
		t.Fatal("缺屏幕录制授权时应报错，不能返回图")
	}
	if !errors.Is(err, screenshot.ErrPermissionDenied) {
		t.Fatalf("错误应含 err.screenshot.permissionDenied，实际: %v", err)
	}
	if !strings.Contains(err.Error(), "屏幕录制") {
		t.Fatalf("错误文案应带授权指引，实际: %v", err)
	}
}

func TestPermissionStatusLocal(t *testing.T) {
	cases := []struct {
		name string
		be   *fakeBackend
		want string
	}{
		{"granted", &fakeBackend{ok: true}, PermGranted},
		{"denied", &fakeBackend{ok: false}, PermDenied},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			svc := &Service{Local: &Local{Host: "nodeA"}, Shot: newTestShot(t, tc.be, t.TempDir())}
			out, err := svc.PermissionStatus(context.Background(), PermissionStatusIn{})
			if err != nil {
				t.Fatalf("PermissionStatus: %v", err)
			}
			if out.ScreenRecording != tc.want {
				t.Fatalf("screenRecording 应为 %s，实际 %s", tc.want, out.ScreenRecording)
			}
			if out.Accessibility != PermUnknown {
				t.Fatalf("辅助功能没有现成接口应返回 unknown，实际 %s", out.Accessibility)
			}
			if out.AccessibilityReason == "" {
				t.Fatal("unknown 必须写明原因，不能只给状态")
			}
		})
	}
}

func TestPermissionStatusLocalRejectsNode(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Shot: newTestShot(t, &fakeBackend{ok: true}, t.TempDir())}
	_, err := svc.PermissionStatus(context.Background(), PermissionStatusIn{Node: "nodeB"})
	if err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("permission.status 传 node 应报 %s，实际: %v", ErrInvalidArgument, err)
	}
}

func TestPermissionStatusLocalNoScreenshotService(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}}
	out, err := svc.PermissionStatus(context.Background(), PermissionStatusIn{})
	if err != nil {
		t.Fatalf("截屏服务缺失不应报错，应返回 unknown + 原因: %v", err)
	}
	if out.ScreenRecording != PermUnknown || out.ScreenRecordingReason == "" {
		t.Fatalf("应返回 unknown 并写明原因: %+v", out)
	}
}

func TestFileSendLocalRejected(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}}
	src := filepath.Join(t.TempDir(), "a.txt")
	if err := os.WriteFile(src, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		in   FileSendIn
	}{
		{"node 留空", FileSendIn{Path: src}},
		{"node 指向本机", FileSendIn{Node: "nodeA", Path: src}}, // nodeA 不在配对表，按未知设备报
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := svc.FileSend(context.Background(), tc.in); err == nil {
				t.Fatal("file.send 缺 node / node 不是已配对设备时应报错")
			}
		})
	}
	// 空 path 也要点名字段。
	lb := newLoopback(t, "allow")
	_, err := lb.service().FileSend(context.Background(), FileSendIn{Node: "nodeB", Path: "  "})
	if err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 path 应报 %s，实际: %v", ErrInvalidArgument, err)
	}
}

func TestThirdBatchUnknownNode(t *testing.T) {
	lb := newLoopback(t, "allow")
	svc := lb.service()
	ctx := context.Background()
	if _, err := svc.ScreenshotList(ctx, ScreenshotListIn{Node: "nope"}); err == nil || !strings.Contains(err.Error(), ErrUnknownNode) {
		t.Fatalf("screenshot.list 未知 node 应报 %s，实际: %v", ErrUnknownNode, err)
	}
	if _, err := svc.ScreenshotCapture(ctx, ScreenshotCaptureIn{Node: "nope"}); err == nil || !strings.Contains(err.Error(), ErrUnknownNode) {
		t.Fatalf("screenshot.capture 未知 node 应报 %s，实际: %v", ErrUnknownNode, err)
	}
}

// ── 真实两节点回环 ───────────────────────────────────────────────

// thirdLoopback 起两个真实节点：B 作为被请求方（pair 服务端 + remote 截屏
// 服务 + transfer 接收端），A 作为发起方（service）。permB 控制 B 的操作权限。
type thirdLoopback struct {
	svc   *Service
	peers *pair.Peers
	ident *pair.Identity
	peerB pair.Peer
}

func newThirdLoopback(t *testing.T, permB string) *thirdLoopback {
	t.Helper()
	lb := newLoopback(t, permB)
	// 取 B 的配对记录（newLoopback 里 A 侧记的是 addrB）。
	var peerB pair.Peer
	for _, p := range lb.peersA.List() {
		if p.Name == "nodeB" {
			peerB = p
		}
	}
	if peerB.Addr == "" {
		t.Fatal("回环里没有 nodeB 的配对记录")
	}

	// B 侧：把截屏服务与发文件接收端挂到同一个 pair.Server 上。
	srvB := lb.serverB
	if srvB == nil {
		t.Fatal("回环里没有 B 的 pair.Server")
	}
	shotB := newTestShot(t, &fakeBackend{
		ds:  []screenshot.Display{{ID: "d1", Width: 640, Height: 480, Primary: true, Scale: 1}},
		img: fakeImage(), ok: true,
	}, t.TempDir())
	rs := remote.NewServer(remote.ServerOptions{
		Service: shotB,
		Name:    func() string { return "nodeB" },
		OpPerm:  func() string { return permB },
		Logger:  quietLog(),
	})
	rs.Register(srvB)

	recvDir := t.TempDir()
	recv := transfer.NewReceiver(transfer.ReceiverOptions{
		Dir:    func() string { return recvDir },
		OpPerm: func() string { return permB },
		Logger: quietLog(),
	})
	recv.Register(srvB)

	svc := &Service{
		Local:      &Local{Host: "nodeA"},
		Peers:      lb.peersA,
		Ident:      lb.identA,
		Log:        quietLog(),
		Shot:       newTestShot(t, &fakeBackend{ds: []screenshot.Display{{ID: "a1", Width: 100, Height: 80, Primary: true}}, img: fakeImage(), ok: true}, t.TempDir()),
		ShotRemote: remote.NewClient(lb.identA, nil, quietLog()),
		Sender:     transfer.NewSender(lb.identA, lb.peersA, transfer.SenderOptions{Logger: quietLog()}),
	}
	return &thirdLoopback{svc: svc, peers: lb.peersA, ident: lb.identA, peerB: peerB}
}

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

func TestThirdBatchLoopbackSuccess(t *testing.T) {
	lb := newThirdLoopback(t, "allow")
	ctx := context.Background()

	// 1) screenshot.list 跨机
	list, err := lb.svc.ScreenshotList(ctx, ScreenshotListIn{Node: "nodeB"})
	if err != nil {
		t.Fatalf("screenshot.list 跨机失败: %v", err)
	}
	if list.Host != "nodeB" || len(list.Displays) != 1 || list.Displays[0].ID != "d1" || list.Displays[0].Width != 640 {
		t.Fatalf("跨机显示器列表不对: %+v", list)
	}

	// 2) screenshot.capture 跨机（display 留空 = 对方主屏）
	cap, err := lb.svc.ScreenshotCapture(ctx, ScreenshotCaptureIn{Node: "nodeB"})
	if err != nil {
		t.Fatalf("screenshot.capture 跨机失败: %v", err)
	}
	if cap.Host != "nodeB" || cap.Display != "d1" || cap.Width != 4 || cap.Height != 3 || cap.Bytes <= 0 {
		t.Fatalf("跨机截图结果不对: %+v", cap)
	}
	if fi, serr := os.Stat(cap.Path); serr != nil || fi.Size() == 0 {
		t.Fatalf("跨机截图应落盘到本机: %v", serr)
	}

	// 3) file.send 跨机
	srcDir := t.TempDir()
	src := filepath.Join(srcDir, "hello.txt")
	if err := os.WriteFile(src, []byte("hello from A"), 0o600); err != nil {
		t.Fatal(err)
	}
	sent, err := lb.svc.FileSend(ctx, FileSendIn{Node: "nodeB", Path: src})
	if err != nil {
		t.Fatalf("file.send 跨机失败: %v", err)
	}
	if sent.TransferID == "" || sent.Name != "hello.txt" || sent.Bytes != int64(len("hello from A")) {
		t.Fatalf("file.send 结果不对: %+v", sent)
	}
	if sent.Host != "nodeB" {
		t.Fatalf("host 应为对端设备名 nodeB，实际 %q", sent.Host)
	}
}

func TestThirdBatchDeniedByOpPermission(t *testing.T) {
	lb := newThirdLoopback(t, "deny")
	ctx := context.Background()

	// screenshot.list 应被对方拒绝（明确错误 + 设备名 + 「操作权限为禁止」）
	if _, err := lb.svc.ScreenshotList(ctx, ScreenshotListIn{Node: "nodeB"}); err == nil {
		t.Fatal("对方操作权限为禁止时 screenshot.list 应被拒")
	} else if !strings.Contains(err.Error(), screenshot.ErrPermissionDenied.Error()) || !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("拒绝原因应包含 %s 与「操作权限为禁止」，实际: %v", screenshot.ErrPermissionDenied, err)
	}

	// screenshot.capture 同理，且不能返回空图。
	out, err := lb.svc.ScreenshotCapture(ctx, ScreenshotCaptureIn{Node: "nodeB"})
	if err == nil {
		t.Fatalf("对方操作权限为禁止时 screenshot.capture 应被拒，实际返回 %+v", out)
	}
	if !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("拒绝原因应写明「操作权限为禁止」，实际: %v", err)
	}
	if out.Path != "" {
		t.Fatalf("被拒时不应有保存路径: %+v", out)
	}

	// file.send 应被拒并带 err.transfer.permissionDenied + 对方设备名。
	src := filepath.Join(t.TempDir(), "x.txt")
	if werr := os.WriteFile(src, []byte("x"), 0o600); werr != nil {
		t.Fatal(werr)
	}
	if _, serr := lb.svc.FileSend(ctx, FileSendIn{Node: "nodeB", Path: src}); serr == nil {
		t.Fatal("对方操作权限为禁止时 file.send 应被拒")
	} else {
		if !strings.Contains(serr.Error(), transferPermDenied) {
			t.Fatalf("应回 %s，实际: %v", transferPermDenied, serr)
		}
		if !strings.Contains(serr.Error(), "nodeB") {
			t.Fatalf("拒绝原因里应写明对方设备名 nodeB，实际: %v", serr)
		}
	}
}

// newLoopback 的 B 侧 server 需要能被拿到（挂截屏与接收端用）。
// 这里通过包级变量在 mcp_test.go 的 newLoopback 里赋值，避免改动已有测试语义。
