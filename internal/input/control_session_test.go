package input

import (
	"context"
	"errors"
	"testing"
)

// 受控端收到 input.session.start / stop：走真实可信通道回环，验证浮窗回调按
// 会话开关（不依赖有没有 input.event 到达）。
func TestSessionSignalLoopback(t *testing.T) {
	c, clk, rec := newControlForTest()
	be := &fakeBackend{perm: true}
	b := newNode(t, "Box-B", nil, nil)
	// 受控端换一个带 Control 的服务（newNode 里那个没有 Control，浮窗不会动）。
	svc := New(Options{Backend: be, Logger: quietLog(), Control: c})
	NewServer(ServerOptions{Service: svc, Name: func() string { return "Box-B" }, Logger: quietLog()}).Register(b.srv)
	a := newNode(t, "Box-A", nil, nil)
	pairBoth(t, a, b)

	cl := NewClient(a.ident, quietLog())
	peerB, ok := a.peers.Get(b.ident.ID)
	if !ok {
		t.Fatal("A 的记录里应有 B")
	}

	if err := cl.SendSession(context.Background(), peerB, "s1", true); err != nil {
		t.Fatalf("session.start 发送失败: %v", err)
	}
	if st := c.State(); !st.Active {
		t.Fatalf("收到 session.start 后受控端应 Active=true，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 1 || !got[0] {
		t.Fatalf("session.start 应回调 onShow(true)，得到 %v", got)
	}

	// 30 秒没有事件：浮窗仍保持
	for i := 0; i < 30; i++ {
		clk.Advance(1 * 1e9)
		c.Tick()
	}
	if !c.State().Active {
		t.Fatal("会话期间 30 秒无事件，浮窗应仍保持")
	}

	if err := cl.SendSession(context.Background(), peerB, "s1", false); err != nil {
		t.Fatalf("session.stop 发送失败: %v", err)
	}
	if c.State().Active {
		t.Fatal("收到 session.stop 后应 Active=false")
	}
	if got := rec.snapshot(); len(got) != 2 || got[1] != false {
		t.Fatalf("session.stop 应回调 onShow(false)，得到 %v", got)
	}
}

// 受控端「操作权限 = 禁止」时，会话信令也要被拒（不因为只是个提示就放行）。
func TestSessionSignalDeniedByOpPerm(t *testing.T) {
	c, _, rec := newControlForTest()
	b := newNode(t, "Box-B", nil, nil)
	svc := New(Options{Backend: &fakeBackend{perm: true}, Logger: quietLog(), Control: c})
	NewServer(ServerOptions{
		Service: svc,
		Name:    func() string { return "Box-B" },
		OpPerm:  func() string { return "deny" },
		Logger:  quietLog(),
	}).Register(b.srv)
	a := newNode(t, "Box-A", nil, nil)
	pairBoth(t, a, b)
	peerB, _ := a.peers.Get(b.ident.ID)

	err := NewClient(a.ident, quietLog()).SendSession(context.Background(), peerB, "s1", true)
	if err == nil {
		t.Fatal("操作权限为禁止时 session.start 应被拒")
	}
	if !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("应返回 err.input.permissionDenied，得到 %v", err)
	}
	if c.State().Active || len(rec.snapshot()) != 0 {
		t.Fatalf("被拒后不应打开浮窗，得到 %+v / %v", c.State(), rec.snapshot())
	}
}

// 旧版本对端（不注册会话 op）：回 unknown op，调用方拿到 ErrSessionUnsupported
// 这个记号（用来只记 debug、退回空闲规则），不算普通失败。
func TestSessionSignalUnknownOpOnOldPeer(t *testing.T) {
	// 构造一个只注册 input.event 的老服务端：不 Register 会话处理。
	b := newNode(t, "Box-B", nil, nil) // 不注册任何 input op = 老对端
	a := newNode(t, "Box-A", nil, nil)
	pairBoth(t, a, b)
	peerB, _ := a.peers.Get(b.ident.ID)

	err := NewClient(a.ident, quietLog()).SendSession(context.Background(), peerB, "s1", true)
	if err == nil {
		t.Fatal("老对端不认会话 op，应返回错误")
	}
	if !errors.Is(err, ErrSessionUnsupported) {
		t.Fatalf("老对端的 unknown op 应包成 ErrSessionUnsupported，得到 %v", err)
	}
}
