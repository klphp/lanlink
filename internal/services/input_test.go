package services

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
)

// fakeBackend 记录注入调用，不发真实系统事件。
type fakeBackend struct {
	mu    sync.Mutex
	perm  bool
	calls []string
}

func (f *fakeBackend) record(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
}

func (f *fakeBackend) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeBackend) Permission() (bool, error) { return f.perm, nil }
func (f *fakeBackend) MoveTo(x, y int) error     { f.record("moveTo"); return nil }
func (f *fakeBackend) MoveBy(dx, dy int) error   { f.record("move"); return nil }
func (f *fakeBackend) MouseDown() error          { f.record("down"); return nil }
func (f *fakeBackend) MouseUp() error            { f.record("up"); return nil }
func (f *fakeBackend) Click() error              { f.record("click"); return nil }
func (f *fakeBackend) RightClick() error         { f.record("rightClick"); return nil }
func (f *fakeBackend) Scroll(dx, dy int) error   { f.record("scroll"); return nil }
func (f *fakeBackend) KeyDown(k string) error    { f.record("keyDown"); return nil }
func (f *fakeBackend) KeyUp(k string) error      { f.record("keyUp"); return nil }
func (f *fakeBackend) TypeText(t string) error   { f.record("type"); return nil }

type svcDiscard struct{}

func (svcDiscard) Write(p []byte) (int, error) { return len(p), nil }

func svcQuietLog() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// svcNode 一个回环节点：本机身份、配对表、配对通道服务端。
type svcNode struct {
	ident *pair.Identity
	peers *pair.Peers
	srv   *pair.Server
	addr  string
}

func newSvcNode(t *testing.T, name string, be input.Backend, opPerm func() string) *svcNode {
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
		svc := input.New(input.Options{Backend: be, Logger: svcQuietLog()})
		input.NewServer(input.ServerOptions{
			Service: svc,
			Name:    func() string { return name },
			OpPerm:  opPerm,
			Logger:  svcQuietLog(),
		}).Register(srv)
	}
	return &svcNode{ident: ident, peers: ps, srv: srv, addr: "127.0.0.1:" + strconv.Itoa(srv.Port())}
}

func (n *svcNode) peerOf(o *svcNode, name string) pair.Peer {
	return pair.Peer{ID: o.ident.ID, Name: name, PubKey: base64.StdEncoding.EncodeToString(o.ident.PublicKey), Addr: o.addr}
}

// TestSendInputEventLoopback 真实两节点回环：配对后注入成功；对方禁止时明确拒绝。
func TestSendInputEventLoopback(t *testing.T) {
	be := &fakeBackend{perm: true}
	perm := "allow"
	b := newSvcNode(t, "Box-B", be, func() string { return perm })
	a := newSvcNode(t, "Box-A", nil, nil)

	// A 的门面：设置存储用临时目录，配对表用 A 的配对表，注入发起方用 A 的身份。
	svc, _, _, peers := newTestService(t)
	_ = peers
	svc.peers = a.peers
	svc.inject = input.NewClient(a.ident, svcQuietLog())

	// 未配对：调用应返回 err.pair.notPaired（不在配对表的设备）。
	if _, err := svc.SendInputEvent(b.ident.ID, InputEvent{Type: input.EventClick}); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("未配对设备 = %v，期望 err.pair.notPaired", err)
	}

	// 互相配对。
	if err := a.peers.Add(a.peerOf(b, "Box-B")); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerOf(a, "Box-A")); err != nil {
		t.Fatal(err)
	}

	n, err := svc.SendInputEvent(b.ident.ID, InputEvent{Type: input.EventMoveTo, X: 12, Y: 34})
	if err != nil {
		t.Fatalf("配对后发事件失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("注入条数 = %d，期望 1", n)
	}
	if got := be.Calls(); len(got) != 1 || got[0] != "moveTo" {
		t.Fatalf("后端调用 = %v，期望 [moveTo]", got)
	}

	// 对方操作权限改为禁止 → 明确拒绝，带设备名。
	perm = "deny"
	be.calls = nil
	_, err = svc.SendInputEvent(b.ident.ID, InputEvent{Type: input.EventClick})
	if !errors.Is(err, input.ErrPermissionDenied) {
		t.Fatalf("禁止时 = %v，期望 err.input.permissionDenied", err)
	}
	if !strings.Contains(err.Error(), "Box-B") {
		t.Fatalf("拒绝文案应带设备名 Box-B: %v", err)
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("禁止时不应注入，实际调用了 %v", be.Calls())
	}
}

// TestSendInputEventUnavailable 没挂上注入发起方时返回 err.lanlink.unavailable。
func TestSendInputEventUnavailable(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	if _, err := svc.SendInputEvent("x", InputEvent{Type: input.EventClick}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("未挂载 = %v，期望 err.lanlink.unavailable", err)
	}
}

var (
	_ = bytes.Repeat
	_ = context.Background
	_ = ed25519.PublicKeySize
)
