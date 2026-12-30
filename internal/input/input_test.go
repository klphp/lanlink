package input

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/klphp/lanlink/internal/pair"
)

// fakeBackend 记录注入调用，不发真实系统事件。
type fakeBackend struct {
	mu      sync.Mutex
	perm    bool
	permErr error
	calls   []string
}

func (f *fakeBackend) record(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	return nil
}

func (f *fakeBackend) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeBackend) Permission() (bool, error) { return f.perm, f.permErr }
func (f *fakeBackend) MoveTo(x, y int) error {
	return f.record("moveTo(" + strconv.Itoa(x) + "," + strconv.Itoa(y) + ")")
}
func (f *fakeBackend) MoveBy(dx, dy int) error {
	return f.record("move(" + strconv.Itoa(dx) + "," + strconv.Itoa(dy) + ")")
}
func (f *fakeBackend) MouseDown() error  { return f.record("down") }
func (f *fakeBackend) MouseUp() error    { return f.record("up") }
func (f *fakeBackend) Click() error      { return f.record("click") }
func (f *fakeBackend) RightClick() error { return f.record("rightClick") }
func (f *fakeBackend) Scroll(dx, dy int) error {
	return f.record("scroll(" + strconv.Itoa(dx) + "," + strconv.Itoa(dy) + ")")
}
func (f *fakeBackend) KeyDown(k string) error  { return f.record("keyDown(" + k + ")") }
func (f *fakeBackend) KeyUp(k string) error    { return f.record("keyUp(" + k + ")") }
func (f *fakeBackend) TypeText(t string) error { return f.record("type(" + t + ")") }

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

func quietLog() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestInjectAllEventTypes(t *testing.T) {
	be := &fakeBackend{perm: true}
	svc := New(Options{Backend: be, Logger: quietLog()})

	cases := []struct {
		ev   Event
		want string
	}{
		{Event{Type: EventMoveTo, X: 10, Y: 20}, "moveTo(10,20)"},
		{Event{Type: EventMove, DX: -3, DY: 4}, "move(-3,4)"},
		{Event{Type: EventMouseDown}, "down"},
		{Event{Type: EventMouseUp}, "up"},
		{Event{Type: EventClick}, "click"},
		{Event{Type: EventRightClick}, "rightClick"},
		{Event{Type: EventScroll, DX: 1, DY: -2}, "scroll(1,-2)"},
		{Event{Type: EventKeyDown, Key: "a"}, "keyDown(a)"},
		{Event{Type: EventKeyUp, Key: "a"}, "keyUp(a)"},
		{Event{Type: EventType, Text: "hi"}, "type(hi)"},
	}
	for _, c := range cases {
		be.calls = nil
		if err := svc.Inject(c.ev); err != nil {
			t.Fatalf("Inject(%+v) 失败: %v", c.ev, err)
		}
		got := be.Calls()
		if len(got) != 1 || got[0] != c.want {
			t.Fatalf("Inject(%+v) 调用 = %v，期望 [%s]", c.ev, got, c.want)
		}
	}
}

func TestInjectInvalidArgument(t *testing.T) {
	be := &fakeBackend{perm: true}
	svc := New(Options{Backend: be, Logger: quietLog()})
	for _, ev := range []Event{
		{},
		{Type: "bogus"},
		{Type: EventKeyDown},
		{Type: EventType},
	} {
		err := svc.Inject(ev)
		if !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("Inject(%+v) = %v，期望 err.input.invalidArgument", ev, err)
		}
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("参数非法时不应调用后端，实际调用了 %v", be.Calls())
	}
}

// 未授权：返回 err.input.permissionDenied 并带指引文案，且不调用后端（不静默成功）。
func TestInjectPermissionDenied(t *testing.T) {
	be := &fakeBackend{perm: false}
	svc := New(Options{Backend: be, Logger: quietLog()})
	err := svc.Inject(Event{Type: EventClick})
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("未授权注入 = %v，期望 err.input.permissionDenied", err)
	}
	if !strings.Contains(err.Error(), "辅助功能") {
		t.Fatalf("错误文案缺辅助功能指引: %v", err)
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("未授权时不应调用后端，实际调用了 %v", be.Calls())
	}

	ok, perr := svc.Permission()
	if perr != nil || ok {
		t.Fatalf("Permission() = (%v,%v)，期望 (false,nil)", ok, perr)
	}
}

func TestUnsupportedBackendWithoutCgo(t *testing.T) {
	// 注入 nil 后端不可用，返回明确错误。
	var svc *Service
	if err := svc.Inject(Event{Type: EventClick}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("nil 服务 Inject = %v，期望 err.input.unsupported", err)
	}
}

// ── 真实节点回环 ──

type loopNode struct {
	ident *pair.Identity
	peers *pair.Peers
	srv   *pair.Server
	addr  string
}

func newNode(t *testing.T, name string, be Backend, opPerm func() string) *loopNode {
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
		svc := New(Options{Backend: be, Logger: quietLog()})
		NewServer(ServerOptions{
			Service: svc,
			Name:    func() string { return name },
			OpPerm:  opPerm,
			Logger:  quietLog(),
		}).Register(srv)
	}
	return &loopNode{ident: ident, peers: ps, srv: srv, addr: "127.0.0.1:" + strconv.Itoa(srv.Port())}
}

func (n *loopNode) peerOf(o *loopNode, name string) pair.Peer {
	return pair.Peer{ID: o.ident.ID, Name: name, PubKey: base64.StdEncoding.EncodeToString(o.ident.PublicKey), Addr: o.addr}
}

func pairBoth(t *testing.T, a, b *loopNode) {
	t.Helper()
	if err := a.peers.Add(a.peerOf(b, "Box-B")); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerOf(a, "Box-A")); err != nil {
		t.Fatal(err)
	}
}

// TestLoopbackSend 回环：未配对被拒；配对 + 允许 → 事件注入成功；对方禁止 → 明确拒绝。
func TestLoopbackSend(t *testing.T) {
	be := &fakeBackend{perm: true}
	perm := "allow"
	b := newNode(t, "Box-B", be, func() string { return perm })
	a := newNode(t, "Box-A", nil, nil)

	cl := NewClient(a.ident, quietLog())

	// 未配对：gRPC 之外的 TLS 通道会拒掉，错误不是 nil。
	if _, err := cl.Send(context.Background(), a.peerOf(b, "Box-B"), []Event{{Type: EventClick}}); err == nil {
		t.Fatal("未配对时发事件应失败")
	}

	pairBoth(t, a, b)
	peerB, ok := a.peers.Get(b.ident.ID)
	if !ok {
		t.Fatal("A 的记录里应有 B")
	}

	events := []Event{
		{Type: EventMoveTo, X: 100, Y: 200},
		{Type: EventClick},
		{Type: EventType, Text: "hello"},
		{Type: EventScroll, DX: 0, DY: -3},
	}
	n, err := cl.Send(context.Background(), peerB, events)
	if err != nil {
		t.Fatalf("配对后发事件失败: %v", err)
	}
	if n != len(events) {
		t.Fatalf("applied = %d，期望 %d", n, len(events))
	}
	got := be.Calls()
	want := []string{"moveTo(100,200)", "click", "type(hello)", "scroll(0,-3)"}
	if len(got) != len(want) {
		t.Fatalf("调用 = %v，期望 %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("调用[%d] = %q，期望 %q", i, got[i], want[i])
		}
	}

	// 对方操作权限改为禁止 → 明确拒绝，带设备名。
	perm = "deny"
	be.calls = nil
	_, err = cl.Send(context.Background(), peerB, []Event{{Type: EventClick}})
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("禁止时发事件 = %v，期望 err.input.permissionDenied", err)
	}
	if !strings.Contains(err.Error(), "Box-B") {
		t.Fatalf("拒绝文案应带设备名 Box-B: %v", err)
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("禁止时不应注入，实际调用了 %v", be.Calls())
	}
}

// TestLoopbackRemoteNoPermission 对方已允许但本机未获辅助功能授权：
// 错误码 err.input.permissionDenied 加指引，原样传回发起方，不当成功。
func TestLoopbackRemoteNoPermission(t *testing.T) {
	be := &fakeBackend{perm: false}
	b := newNode(t, "Box-B", be, func() string { return "allow" })
	a := newNode(t, "Box-A", nil, nil)
	pairBoth(t, a, b)
	peerB, _ := a.peers.Get(b.ident.ID)

	cl := NewClient(a.ident, quietLog())
	_, err := cl.Send(context.Background(), peerB, []Event{{Type: EventClick}})
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("对方未授权 = %v，期望 err.input.permissionDenied", err)
	}
	if !strings.Contains(err.Error(), "辅助功能") {
		t.Fatalf("错误文案缺指引: %v", err)
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("未授权时不应注入，实际调用了 %v", be.Calls())
	}
}

// TestBatching 超过一批上限时自动分多批送达，条数不丢。
func TestBatching(t *testing.T) {
	be := &fakeBackend{perm: true}
	b := newNode(t, "Box-B", be, func() string { return "allow" })
	a := newNode(t, "Box-A", nil, nil)
	pairBoth(t, a, b)
	peerB, _ := a.peers.Get(b.ident.ID)

	cl := NewClient(a.ident, quietLog())
	events := make([]Event, maxEventsPerRequest+5)
	for i := range events {
		events[i] = Event{Type: EventClick}
	}
	n, err := cl.Send(context.Background(), peerB, events)
	if err != nil {
		t.Fatalf("批量发送失败: %v", err)
	}
	if n != len(events) {
		t.Fatalf("applied = %d，期望 %d", n, len(events))
	}
}
