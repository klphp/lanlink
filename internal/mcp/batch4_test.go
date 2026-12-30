package mcp

// 第四批工具测试（batch4_test.go）：display.list / window.list / ui.tree / ui.find。
// 本机路径用注入的假 uiapi 后端；跨机路径走两个真实节点回环（pair.NewServer +
// pair.Call），不碰真实窗口系统、不依赖屏幕录制/辅助功能授权。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/uiapi"
)

// fakeUIBackend 假的界面后端（单测注入）。
type fakeUIBackend struct {
	permOK  bool
	windows []uiapi.Window
	tree    *uiapi.Node
	pid     int
}

func (f *fakeUIBackend) Permission() (bool, error) { return f.permOK, nil }
func (f *fakeUIBackend) Windows() ([]uiapi.Window, error) {
	return f.windows, nil
}
func (f *fakeUIBackend) ResolveApp(string) (int, error) {
	if f.pid != 0 {
		return f.pid, nil
	}
	return 4242, nil
}
func (f *fakeUIBackend) Tree(int, int) (*uiapi.Node, error) { return f.tree, nil }

// wideTree 一棵 12 个按钮 + 1 个窗口的树（用来测 maxNodes 截断与 total）。
func wideTree() *uiapi.Node {
	root := &uiapi.Node{Role: "AXWindow", Title: "Main", Width: 1200, Height: 800}
	for i := 0; i < 12; i++ {
		root.Children = append(root.Children, &uiapi.Node{
			Role: "AXButton", Title: fmt.Sprintf("btn%02d", i),
			X: i * 10, Y: 20, Width: 60, Height: 24,
		})
	}
	return root
}

func fakeUISvc(permOK bool, tree *uiapi.Node) *uiapi.Service {
	return uiapi.New(uiapi.Options{
		Logger: quietLog(),
		Backend: &fakeUIBackend{
			permOK: permOK,
			windows: []uiapi.Window{
				{Title: "Main", App: "Finder", PID: 111, X: 0, Y: 0, Width: 800, Height: 600, Front: true, WindowID: "w1"},
				{Title: "Docs", App: "Safari", PID: 222, X: 10, Y: 20, Width: 600, Height: 400, Front: false, WindowID: "w2"},
			},
			tree: tree,
			pid:  4242,
		},
	})
}

// 本机：window.list 按前后台顺序、字段齐全。
func TestWindowListLocal(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), UI: fakeUISvc(true, wideTree())}
	out, err := svc.WindowList(context.Background(), WindowListIn{})
	if err != nil {
		t.Fatalf("window.list 本机失败: %v", err)
	}
	if out.Host != "nodeA" || out.At == "" {
		t.Fatalf("应带 host/at：%+v", out)
	}
	if len(out.Windows) != 2 || !out.Windows[0].Front || out.Windows[1].Front {
		t.Fatalf("窗口顺序/前后台标记不对：%+v", out.Windows)
	}
	if out.Windows[0].WindowID != "w1" || out.Windows[0].PID != 111 || out.Windows[0].App != "Finder" {
		t.Fatalf("字段不对：%+v", out.Windows[0])
	}
}

// 本机：无辅助功能授权 → 明确 permissionDenied + 指引，不返回空列表。
func TestUIRemoteNoPermission(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), UI: fakeUISvc(false, wideTree())}
	for name, fn := range map[string]func() error{
		"window.list": func() error { _, err := svc.WindowList(context.Background(), WindowListIn{}); return err },
		"ui.tree":     func() error { _, err := svc.UITree(context.Background(), UITreeIn{}); return err },
		"ui.find":     func() error { _, err := svc.UIFind(context.Background(), UIFindIn{Role: "AXButton"}); return err },
	} {
		err := fn()
		if !errors.Is(err, uiapi.ErrPermissionDenied) {
			t.Fatalf("%s 无权限应回 err.uiapi.permissionDenied，实际: %v", name, err)
		}
		if !strings.Contains(err.Error(), "辅助功能") {
			t.Fatalf("%s 文案应带授权指引，实际: %v", name, err)
		}
	}
}

// 本机：ui.tree 超过 maxNodes → truncated=true 且 total 是整棵树的节点数。
func TestUITreeTruncatedLocal(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), UI: fakeUISvc(true, wideTree())}
	out, err := svc.UITree(context.Background(), UITreeIn{App: "Finder", MaxNodes: 5})
	if err != nil {
		t.Fatalf("ui.tree 本机失败: %v", err)
	}
	if !out.Truncated || out.Nodes != 5 || out.Total != 13 {
		t.Fatalf("截断口径不对：nodes=%d total=%d truncated=%v", out.Nodes, out.Total, out.Truncated)
	}
	if out.PID != 4242 || out.App != "Finder" {
		t.Fatalf("app/pid 不对：%+v", out)
	}
	if strings.Count(out.Text, "\n") != 5 {
		t.Fatalf("文本应只写 5 行，实际 %d 行：\n%s", strings.Count(out.Text, "\n"), out.Text)
	}
}

// 本机：ui.find 条件必填；命中带路径与位置。
func TestUIFindLocal(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), UI: fakeUISvc(true, wideTree())}
	if _, err := svc.UIFind(context.Background(), UIFindIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("一个条件都不给应报 invalidArgument，实际: %v", err)
	}
	out, err := svc.UIFind(context.Background(), UIFindIn{TitleContains: "btn0"})
	if err != nil {
		t.Fatalf("ui.find 本机失败: %v", err)
	}
	if len(out.Matches) != 10 || out.Total != 10 {
		t.Fatalf("应命中 btn00–btn09 共 10 条，实际 len=%d total=%d", len(out.Matches), out.Total)
	}
	if out.Matches[0].Role != "AXButton" || out.Matches[0].Path == "" || out.Matches[0].Width != 60 {
		t.Fatalf("命中节点字段不全：%+v", out.Matches[0])
	}
	// 超过 50 条截断（这里 13 个节点只命中 10 条，再补一个全匹配用例）。
	all, err := svc.UIFind(context.Background(), UIFindIn{Role: "AXButton", MaxDepth: 3})
	if err != nil {
		t.Fatalf("ui.find 全匹配失败: %v", err)
	}
	if len(all.Matches) != 12 || all.Truncated {
		t.Fatalf("12 条不应截断：len=%d truncated=%v", len(all.Matches), all.Truncated)
	}
}

// 跨机回环：B 侧挂 uiapi，A 侧用 nodeB 调 window.list / ui.tree / ui.find。
type fourthLoopback struct {
	svc *Service
}

func newFourthLoopback(t *testing.T, permB string, permA11y bool) *fourthLoopback {
	t.Helper()
	lb := newLoopback(t, permB)
	if lb.serverB == nil {
		t.Fatal("回环里没有 B 的 pair.Server")
	}

	// B 侧：界面服务（假后端）+ 截屏（display.list 复用 screen.displays）。
	shotB := newTestShot(t, &fakeBackend{
		ds:  []screenshot.Display{{ID: "d1", Width: 1920, Height: 1080, Primary: true, Scale: 1}},
		img: fakeImage(), ok: true,
	}, t.TempDir())
	rs := remote.NewServer(remote.ServerOptions{
		Service: shotB,
		Name:    func() string { return "nodeB" },
		OpPerm:  func() string { return permB },
		Logger:  quietLog(),
	})
	rs.Register(lb.serverB)

	uiB := fakeUISvc(permA11y, wideTree())
	// 复用 mcp 自己的 RemoteServer 注册 mcp.* 操作（含本批 mcp.windows / mcp.uitree / mcp.uifind）。
	prs := &RemoteServer{
		Local:  &Local{Host: "nodeB"},
		Name:   func() string { return "nodeB" },
		OpPerm: func() string { return permB },
		Log:    quietLog(),
		UI:     uiB,
	}
	prs.Register(lb.serverB)

	svc := &Service{
		Local:      &Local{Host: "nodeA"},
		Peers:      lb.peersA,
		Ident:      lb.identA,
		Log:        quietLog(),
		Shot:       newTestShot(t, &fakeBackend{ok: true}, t.TempDir()),
		ShotRemote: remote.NewClient(lb.identA, nil, quietLog()),
		UI:         fakeUISvc(permA11y, wideTree()),
	}
	return &fourthLoopback{svc: svc}
}

func TestFourthBatchLoopbackSuccess(t *testing.T) {
	lb := newFourthLoopback(t, "allow", true)
	ctx := context.Background()

	// display.list：跨机复用 screen.displays。
	dl, err := lb.svc.DisplayList(ctx, DisplayListIn{Node: "nodeB"})
	if err != nil {
		t.Fatalf("display.list 跨机失败: %v", err)
	}
	if dl.Host != "nodeB" || len(dl.Displays) != 1 || dl.Displays[0].Width != 1920 {
		t.Fatalf("display.list 结果不对：%+v", dl)
	}

	// window.list
	wl, err := lb.svc.WindowList(ctx, WindowListIn{Node: "nodeB"})
	if err != nil {
		t.Fatalf("window.list 跨机失败: %v", err)
	}
	if wl.Host != "nodeB" || len(wl.Windows) != 2 || !wl.Windows[0].Front {
		t.Fatalf("window.list 结果不对：%+v", wl)
	}

	// ui.tree（截断）
	tr, err := lb.svc.UITree(ctx, UITreeIn{Node: "nodeB", App: "Finder", MaxNodes: 4})
	if err != nil {
		t.Fatalf("ui.tree 跨机失败: %v", err)
	}
	if tr.Host != "nodeB" || !tr.Truncated || tr.Nodes != 4 || tr.Total != 13 {
		t.Fatalf("ui.tree 跨机结果不对：%+v", tr)
	}

	// ui.find
	fd, err := lb.svc.UIFind(ctx, UIFindIn{Node: "nodeB", Title: "btn01"})
	if err != nil {
		t.Fatalf("ui.find 跨机失败: %v", err)
	}
	if fd.Host != "nodeB" || len(fd.Matches) != 1 || fd.Matches[0].Title != "btn01" {
		t.Fatalf("ui.find 跨机结果不对：%+v", fd)
	}
}

func TestFourthBatchLoopbackDenied(t *testing.T) {
	lb := newFourthLoopback(t, "deny", true)
	ctx := context.Background()

	if _, err := lb.svc.WindowList(ctx, WindowListIn{Node: "nodeB"}); err == nil || !strings.Contains(err.Error(), ErrPermissionDenied) || !strings.Contains(err.Error(), "nodeB") {
		t.Fatalf("window.list 对方禁止应回 permissionDenied + 设备名，实际: %v", err)
	}
	if _, err := lb.svc.UITree(ctx, UITreeIn{Node: "nodeB"}); err == nil || !strings.Contains(err.Error(), ErrPermissionDenied) {
		t.Fatalf("ui.tree 对方禁止应回 permissionDenied，实际: %v", err)
	}
	if _, err := lb.svc.UIFind(ctx, UIFindIn{Node: "nodeB", Role: "AXButton"}); err == nil || !strings.Contains(err.Error(), ErrPermissionDenied) {
		t.Fatalf("ui.find 对方禁止应回 permissionDenied，实际: %v", err)
	}
}

// 远程被请求方是「有授权但假后端」：A 侧拿到的 host 是对端名、at 有值。
func TestFourthBatchUnknownNode(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), UI: fakeUISvc(true, wideTree()), NewCaller: func(pair.Peer) Caller {
		t.Fatal("未知 node 不应发起远程调用")
		return nil
	}}
	if _, err := svc.WindowList(context.Background(), WindowListIn{Node: "no-such-node"}); err == nil || !strings.Contains(err.Error(), ErrUnknownNode) {
		t.Fatalf("未知 node 应回 err.mcp.unknownNode，实际: %v", err)
	}
}

// 编译期确认 slog 在本文件被用到（quietLog 返回 *slog.Logger）。
var _ = slog.Default
