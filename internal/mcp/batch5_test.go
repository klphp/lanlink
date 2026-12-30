package mcp

// 第五批工具测试（batch5_test.go）：input.event / input.permission。
// 本机路径用注入的假 input 后端（不真发系统事件）；跨机路径走两个真实节点回环
// （pair.NewServer + pair.Call），不碰真实鼠标键盘。

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
)

// fakeInputBackend 假的键鼠注入后端：只记录调用，不发系统事件。
type fakeInputBackend struct {
	mu    sync.Mutex
	perm  bool
	calls []string
}

func (f *fakeInputBackend) record(s string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, s)
	return nil
}

func (f *fakeInputBackend) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeInputBackend) Permission() (bool, error) { return f.perm, nil }
func (f *fakeInputBackend) MoveTo(x, y int) error     { return f.record("moveTo") }
func (f *fakeInputBackend) MoveBy(dx, dy int) error   { return f.record("move") }
func (f *fakeInputBackend) MouseDown() error          { return f.record("mouseDown") }
func (f *fakeInputBackend) MouseUp() error            { return f.record("mouseUp") }
func (f *fakeInputBackend) Click() error              { return f.record("click") }
func (f *fakeInputBackend) RightClick() error         { return f.record("rightClick") }
func (f *fakeInputBackend) Scroll(dx, dy int) error   { return f.record("scroll") }
func (f *fakeInputBackend) KeyDown(k string) error    { return f.record("keyDown:" + k) }
func (f *fakeInputBackend) KeyUp(k string) error      { return f.record("keyUp:" + k) }
func (f *fakeInputBackend) TypeText(t string) error   { return f.record("type:" + t) }

func fakeInputSvc(perm bool) (*input.Service, *fakeInputBackend) {
	be := &fakeInputBackend{perm: perm}
	return input.New(input.Options{Backend: be, Logger: quietLog()}), be
}

// ── 本机路径 ─────────────────────────────────────────────────────

func TestInputEventLocal(t *testing.T) {
	isvc, be := fakeInputSvc(true)
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), Input: isvc}

	out, err := svc.InputEvent(context.Background(), InputEventIn{Type: "click"})
	if err != nil {
		t.Fatalf("本机 input.event 失败: %v", err)
	}
	if out.Host != "nodeA" || out.At == "" || out.Applied != 1 || out.Type != "click" {
		t.Fatalf("返回字段不对：%+v", out)
	}
	if got := be.Calls(); len(got) != 1 || got[0] != "click" {
		t.Fatalf("应只注入一条 click，实际 %v", got)
	}

	// 十种类型都能注入（各自带必需参数）。
	cases := []InputEventIn{
		{Type: "moveTo", X: 10, Y: 20},
		{Type: "move", DX: -3, DY: 4},
		{Type: "mouseDown"},
		{Type: "mouseUp"},
		{Type: "rightClick"},
		{Type: "scroll", DX: 1, DY: -2},
		{Type: "keyDown", Key: "a"},
		{Type: "keyUp", Key: "a"},
		{Type: "type", Text: "hello"},
	}
	for _, c := range cases {
		if _, err := svc.InputEvent(context.Background(), c); err != nil {
			t.Fatalf("type=%s 应成功，实际: %v", c.Type, err)
		}
	}
}

// 本机未获辅助功能授权 → err.input.permissionDenied 加指引，绝不返回成功。
func TestInputEventLocalNoPermission(t *testing.T) {
	isvc, be := fakeInputSvc(false)
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), Input: isvc}

	_, err := svc.InputEvent(context.Background(), InputEventIn{Type: "click"})
	if err == nil {
		t.Fatal("未授权时应报错，不能返回成功")
	}
	if !errors.Is(err, input.ErrPermissionDenied) {
		t.Fatalf("应为 err.input.permissionDenied，实际: %v", err)
	}
	if !strings.Contains(err.Error(), "辅助功能") {
		t.Fatalf("文案应带授权指引，实际: %v", err)
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("未授权不应真的注入，实际调了 %v", be.Calls())
	}
}

// 事件类型 / 参数不合法 → err.input.invalidArgument，且不发出去。
func TestInputEventInvalidArgument(t *testing.T) {
	isvc, be := fakeInputSvc(true)
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), Input: isvc}
	for _, in := range []InputEventIn{
		{Type: ""},
		{Type: "bogus"},
		{Type: "keyDown"},
		{Type: "type"},
	} {
		_, err := svc.InputEvent(context.Background(), in)
		if err == nil || !errors.Is(err, input.ErrInvalidArgument) {
			t.Fatalf("type=%q 应回 err.input.invalidArgument，实际: %v", in.Type, err)
		}
	}
	if len(be.Calls()) != 0 {
		t.Fatalf("参数不合法不应注入，实际 %v", be.Calls())
	}
}

func TestInputPermissionLocal(t *testing.T) {
	isvc, _ := fakeInputSvc(true)
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), Input: isvc}
	out, err := svc.InputPermission(context.Background(), InputPermissionIn{})
	if err != nil {
		t.Fatalf("本机 input.permission 失败: %v", err)
	}
	if out.Host != "nodeA" || out.At == "" || !out.Granted || out.Hint != "" {
		t.Fatalf("已授权时返回不对：%+v", out)
	}

	isvc2, _ := fakeInputSvc(false)
	svc2 := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), Input: isvc2}
	out2, err := svc2.InputPermission(context.Background(), InputPermissionIn{})
	if err != nil {
		t.Fatalf("未授权时 input.permission 不该报错（状态查询）：%v", err)
	}
	if out2.Granted || !strings.Contains(out2.Hint, "辅助功能") {
		t.Fatalf("未授权应 granted=false 且带指引：%+v", out2)
	}
}

// 没显式注入 Input 时按当前平台懒构造一个（不是返回 nil / 不是报「不可用」）；
// 这里只查指针非空，不调用 Inject，避免真机上真发事件。
func TestInputLazyService(t *testing.T) {
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog()}
	if svc.inputSvc() == nil {
		t.Fatal("未注入 Input 时应懒构造出注入服务")
	}
	if svc.inputCli() != nil {
		t.Fatal("没有本机身份时不应凭空造出跨机客户端")
	}
	rs := &RemoteServer{Local: &Local{Host: "nodeB"}, Log: quietLog()}
	if rs.inputSvc() == nil {
		t.Fatal("被请求方未注入 Input 时也应懒构造出注入服务")
	}
}

func TestInputEventUnknownNode(t *testing.T) {
	isvc, _ := fakeInputSvc(true)
	svc := &Service{Local: &Local{Host: "nodeA"}, Log: quietLog(), Input: isvc, NewCaller: func(pair.Peer) Caller {
		t.Fatal("未知 node 不应发起远程调用")
		return nil
	}}
	if _, err := svc.InputEvent(context.Background(), InputEventIn{Node: "no-such-node", Type: "click"}); err == nil ||
		!strings.Contains(err.Error(), ErrUnknownNode) {
		t.Fatalf("未知 node 应回 err.mcp.unknownNode，实际: %v", err)
	}
}

// ── 跨机回环（两个真实节点）────────────────────────────────────────

// newFifthLoopback 在回环里挂上 B 侧的键鼠注入服务（input.Server 建 input.event 通道）
// 与 MCP 的 RemoteServer（建 mcp.inputperm 通道）。
func newFifthLoopback(t *testing.T, permB string, grantedB bool) (*Service, *fakeInputBackend) {
	t.Helper()
	lb := newLoopback(t, permB)
	if lb.serverB == nil {
		t.Fatal("回环里没有 B 的 pair.Server")
	}
	isvcB, beB := fakeInputSvc(grantedB)
	inSrv := input.NewServer(input.ServerOptions{
		Service: isvcB,
		Name:    func() string { return "nodeB" },
		OpPerm:  func() string { return permB },
		Logger:  quietLog(),
	})
	inSrv.Register(lb.serverB)

	prs := &RemoteServer{
		Local:  &Local{Host: "nodeB"},
		Name:   func() string { return "nodeB" },
		OpPerm: func() string { return permB },
		Log:    quietLog(),
		Input:  isvcB,
	}
	prs.Register(lb.serverB)

	svc := &Service{
		Local:       &Local{Host: "nodeA"},
		Peers:       lb.peersA,
		Ident:       lb.identA,
		Log:         quietLog(),
		Input:       input.New(input.Options{Backend: &fakeInputBackend{perm: true}, Logger: quietLog()}),
		InputClient: input.NewClient(lb.identA, quietLog()),
	}
	return svc, beB
}

// 跨机成功：A 对 nodeB 发 moveTo / type，B 的假后端真的被调到；input.permission 也通。
func TestFifthBatchLoopbackSuccess(t *testing.T) {
	svc, beB := newFifthLoopback(t, "allow", true)
	ctx := context.Background()

	out, err := svc.InputEvent(ctx, InputEventIn{Node: "nodeB", Type: "moveTo", X: 10, Y: 20})
	if err != nil {
		t.Fatalf("跨机 input.event 失败: %v", err)
	}
	if out.Host != "nodeB" || out.Applied != 1 || out.At == "" {
		t.Fatalf("跨机返回不对：%+v", out)
	}
	if _, err := svc.InputEvent(ctx, InputEventIn{Node: "nodeB", Type: "type", Text: "hi"}); err != nil {
		t.Fatalf("跨机 type 失败: %v", err)
	}
	if got := beB.Calls(); len(got) != 2 || got[0] != "moveTo" || got[1] != "type:hi" {
		t.Fatalf("B 侧应收到 moveTo 与 type:hi，实际 %v", got)
	}

	pm, err := svc.InputPermission(ctx, InputPermissionIn{Node: "nodeB"})
	if err != nil {
		t.Fatalf("跨机 input.permission 失败: %v", err)
	}
	if pm.Host != "nodeB" || !pm.Granted || pm.Hint != "" {
		t.Fatalf("跨机授权状态不对：%+v", pm)
	}
}

// 跨机 B 未获辅助功能授权 → 明确 err.input.permissionDenied 加指引，且不真的注入。
func TestFifthBatchLoopbackNoPermission(t *testing.T) {
	svc, beB := newFifthLoopback(t, "allow", false)
	ctx := context.Background()

	_, err := svc.InputEvent(ctx, InputEventIn{Node: "nodeB", Type: "click"})
	if err == nil {
		t.Fatal("B 未授权时应报错，不能返回成功")
	}
	if !strings.Contains(err.Error(), input.ErrPermissionDenied.Error()) {
		t.Fatalf("应回 err.input.permissionDenied，实际: %v", err)
	}
	if !strings.Contains(err.Error(), "辅助功能") {
		t.Fatalf("文案应带授权指引，实际: %v", err)
	}
	if len(beB.Calls()) != 0 {
		t.Fatalf("未授权不应注入，实际 %v", beB.Calls())
	}
	// 授权状态查询在未授权时不该报错，而是 granted=false + hint。
	pm, perr := svc.InputPermission(ctx, InputPermissionIn{Node: "nodeB"})
	if perr != nil {
		t.Fatalf("input.permission 查询不该失败：%v", perr)
	}
	if pm.Granted || !strings.Contains(pm.Hint, "辅助功能") {
		t.Fatalf("未授权应 granted=false 带指引：%+v", pm)
	}
}

// 跨机对方操作权限=禁止 → 明确拒绝并带设备名，且不真的注入。
func TestFifthBatchLoopbackDenied(t *testing.T) {
	svc, beB := newFifthLoopback(t, "deny", true)
	ctx := context.Background()

	_, err := svc.InputEvent(ctx, InputEventIn{Node: "nodeB", Type: "click"})
	if err == nil {
		t.Fatal("对方操作权限为禁止时应拒绝")
	}
	if !strings.Contains(err.Error(), input.ErrPermissionDenied.Error()) {
		t.Fatalf("应回带设备名的拒绝，实际: %v", err)
	}
	if !strings.Contains(err.Error(), "nodeB") {
		t.Fatalf("文案应写明是哪台设备，实际: %v", err)
	}
	if !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("文案应说明操作权限为禁止，实际: %v", err)
	}
	if len(beB.Calls()) != 0 {
		t.Fatalf("被拒绝时不应注入，实际 %v", beB.Calls())
	}

	if _, perr := svc.InputPermission(ctx, InputPermissionIn{Node: "nodeB"}); perr == nil {
		t.Fatal("对方操作权限为禁止时 input.permission 也应返回拒绝")
	}
}
