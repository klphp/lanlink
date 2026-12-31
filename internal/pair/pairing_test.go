package pair

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// pairingNode 回环节点：独立配置目录、独立身份、独立配对服务端与可信通道。
type pairingNode struct {
	dir       string
	name      string
	ident     *Identity
	peers     *Peers
	pairing   *Pairing
	srv       *Server
	clockSkew atomic.Int64 // 时钟偏移（纳秒），测试里拨动它模拟时间流逝
	nowFn     func() time.Time
	trustAddr string // 可信通道地址（测试用随机端口）
}

func newPairingNode(t *testing.T, name string) *pairingNode {
	t.Helper()
	dir := t.TempDir()
	ident, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("创建身份失败：%v", err)
	}
	ps, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("打开配对记录失败：%v", err)
	}
	n := &pairingNode{dir: dir, name: name, ident: ident, peers: ps}
	n.nowFn = func() time.Time { return time.Now().Add(time.Duration(n.clockSkew.Load())) }

	pr := NewPairing(ident, ps, PairingOptions{Name: name, Port: -1, Now: n.nowFn})
	if err := pr.Start(); err != nil {
		t.Fatalf("启动配对服务失败：%v", err)
	}
	t.Cleanup(func() { _ = pr.Close() })
	n.pairing = pr

	srv, err := NewServer(ident, ps, ServerOptions{Name: name, Port: -1})
	if err != nil {
		t.Fatalf("创建可信通道失败：%v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("启动可信通道失败：%v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	n.srv = srv
	n.trustAddr = "127.0.0.1:" + strconv.Itoa(srv.Port())
	return n
}

func (n *pairingNode) pairAddr() string {
	return "127.0.0.1:" + strconv.Itoa(n.pairing.Port())
}

// peer 生成指向该节点的配对记录（可信通道地址用随机端口，仅测试用）。
func (n *pairingNode) peer() Peer {
	return Peer{
		ID:     n.ident.ID,
		Name:   n.name,
		PubKey: base64.StdEncoding.EncodeToString(n.ident.PublicKey),
		Addr:   n.trustAddr,
	}
}

// TestPairingCodeSuccess 两个真实节点：A 生成码，B 用码配对 → 双方 peers 互相
// 记录，随后 B 走可信通道 ping A 能通。
func TestPairingCodeSuccess(t *testing.T) {
	a := newPairingNode(t, "A")
	b := newPairingNode(t, "B")

	code, exp, err := a.pairing.StartPairing(PairTTL)
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	if len(code) != 6 {
		t.Fatalf("配对码应为 6 位数字，得到 %q", code)
	}
	if !exp.After(time.Now()) {
		t.Fatalf("到期时间应在将来：%v", exp)
	}

	peerA, err := PairAt(context.Background(), a.pairAddr(), b.ident, b.peers, code, b.name)
	if err != nil {
		t.Fatalf("PairAt 应成功：%v", err)
	}
	if peerA.ID != a.ident.ID || peerA.Name != "A" {
		t.Fatalf("返回的 A 记录不对：%+v", peerA)
	}
	if want := base64.StdEncoding.EncodeToString(a.ident.PublicKey); peerA.PubKey != want {
		t.Fatalf("返回的 A 公钥不对")
	}

	// B 侧写了 A；A 侧写了 B。
	if !b.peers.IsPaired(a.ident.ID) {
		t.Fatalf("B 的 peers 应记下 A")
	}
	gotB, ok := a.peers.Get(b.ident.ID)
	if !ok {
		t.Fatalf("A 的 peers 应记下 B")
	}
	if gotB.Name != "B" {
		t.Fatalf("A 侧 B 记录名字不对：%+v", gotB)
	}
	if want := base64.StdEncoding.EncodeToString(b.ident.PublicKey); gotB.PubKey != want {
		t.Fatalf("A 侧记的 B 公钥应来自客户端证书")
	}

	// 配对完成后走可信通道 ping：用随机端口地址（PairAt 写的 Addr 是生产端口）。
	resp, err := Call(context.Background(), a.trustAddr, b.ident, a.peer(), Request{Op: "ping"})
	if err != nil {
		t.Fatalf("配对后 ping 应成功：%v", err)
	}
	if !resp.OK || resp.ID != a.ident.ID {
		t.Fatalf("ping 响应不对：%+v", resp)
	}
}

// TestPairingBadCode 码不对 → err.pair.badCode，双方都不写记录。
func TestPairingBadCode(t *testing.T) {
	a := newPairingNode(t, "A")
	b := newPairingNode(t, "B")

	if _, _, err := a.pairing.StartPairing(PairTTL); err != nil {
		t.Fatal(err)
	}
	_, err := PairAt(context.Background(), a.pairAddr(), b.ident, b.peers, "000000", b.name)
	if !errors.Is(err, ErrBadCode) {
		t.Fatalf("码错应返回 ErrBadCode，得到：%v", err)
	}
	if a.peers.IsPaired(b.ident.ID) || b.peers.IsPaired(a.ident.ID) {
		t.Fatalf("码错不应写任何配对记录")
	}
}

// TestPairingCodeExpired 码过期 → err.pair.codeExpired，不写记录。
func TestPairingCodeExpired(t *testing.T) {
	a := newPairingNode(t, "A")
	b := newPairingNode(t, "B")

	code, _, err := a.pairing.StartPairing(PairTTL)
	if err != nil {
		t.Fatal(err)
	}
	// 把 A 的时钟拨到有效期之后（原子写，避免与服务端协程竞争）。
	a.clockSkew.Store(int64(PairTTL + time.Second))

	_, err = PairAt(context.Background(), a.pairAddr(), b.ident, b.peers, code, b.name)
	if !errors.Is(err, ErrCodeExpired) {
		t.Fatalf("过期码应返回 ErrCodeExpired，得到：%v", err)
	}
	if a.peers.IsPaired(b.ident.ID) || b.peers.IsPaired(a.ident.ID) {
		t.Fatalf("过期码不应写任何配对记录")
	}
}

// TestPairingCodeUsed 一次性：用过的码再用 → err.pair.codeUsed。
func TestPairingCodeUsed(t *testing.T) {
	a := newPairingNode(t, "A")
	b := newPairingNode(t, "B")
	c := newPairingNode(t, "C")

	code, _, err := a.pairing.StartPairing(PairTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PairAt(context.Background(), a.pairAddr(), b.ident, b.peers, code, b.name); err != nil {
		t.Fatalf("首次配对应成功：%v", err)
	}
	// 同一个码再给 C 用：应报已使用，C 不得被加进 A 的 peers。
	_, err = PairAt(context.Background(), a.pairAddr(), c.ident, c.peers, code, c.name)
	if !errors.Is(err, ErrCodeUsed) {
		t.Fatalf("重复使用应返回 ErrCodeUsed，得到：%v", err)
	}
	if a.peers.IsPaired(c.ident.ID) {
		t.Fatalf("重复使用不应把 C 写进 A 的 peers")
	}
	if c.peers.IsPaired(a.ident.ID) {
		t.Fatalf("重复使用不应把 A 写进 C 的 peers")
	}
}

// TestUnpairedPeerStillRejected 配对完成后，没配对的第三台走可信通道仍被拒。
func TestUnpairedPeerStillRejected(t *testing.T) {
	a := newPairingNode(t, "A")
	b := newPairingNode(t, "B")
	c := newPairingNode(t, "C")

	code, _, err := a.pairing.StartPairing(PairTTL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PairAt(context.Background(), a.pairAddr(), b.ident, b.peers, code, b.name); err != nil {
		t.Fatal(err)
	}

	// B 已配对：ping A 通。
	if resp, err := Call(context.Background(), a.trustAddr, b.ident, a.peer(), Request{Op: "ping"}); err != nil || !resp.OK {
		t.Fatalf("已配对的 B 调 A 应成功：resp=%+v err=%v", resp, err)
	}

	// C 没配过：就算它自己伪造一份「A 已配对」的记录，用错私钥也过不了握手。
	_, err = Call(context.Background(), a.trustAddr, c.ident, a.peer(), Request{Op: "ping"})
	if err == nil {
		t.Fatalf("未配对的 C 调 A 应被拒")
	}
	if !errors.Is(err, ErrNotPaired) && !errors.Is(err, ErrPeerKeyMismatch) {
		// 客户端在握手期看到的错误可能来自服务端中断；至少要是个错误，不是成功。
		t.Logf("未配对握手错误（可接受）：%v", err)
	}
	_ = c.peer()
}

// TestPairDeniedByOpPermission 界面已不再显示配对码，但配对端口上的 op:"pair"
// 分发仍在监听：本机「操作权限 = 禁止」时必须回 permissionDenied，且不写 peers.json。
func TestPairDeniedByOpPermission(t *testing.T) {
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	dir := t.TempDir()
	bID, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatal(err)
	}
	bPeers, err := OpenPeers(dir)
	if err != nil {
		t.Fatal(err)
	}
	bp := NewPairing(bID, bPeers, PairingOptions{
		Name: "B", Port: -1, Logger: logger,
		OpPerm: func() string { return "deny" },
	})
	if err := bp.Start(); err != nil {
		t.Fatalf("pairing start: %v", err)
	}
	t.Cleanup(func() { _ = bp.Close() })
	code, _, err := bp.StartPairing(PairTTL)
	if err != nil {
		t.Fatal(err)
	}
	bAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(bp.Port()))

	aID, aPeers, _, _ := startPairingFor(t, "A", 50002)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if _, err := PairAt(ctx, bAddr, aID, aPeers, code, "A"); err == nil {
		t.Fatal("本机操作权限为禁止时配对码入口应当被拒，不能静默成功")
	} else if !errors.Is(err, ErrPairPermissionDenied) {
		t.Fatalf("拒绝原因应为 ErrPairPermissionDenied（errors.Is）：%v", err)
	} else if !strings.Contains(err.Error(), "err.pair.permissionDenied") {
		t.Fatalf("拒绝原因应带 err.pair.permissionDenied：%v", err)
	}
	if n := len(bPeers.List()); n != 0 {
		t.Fatalf("deny 时本机 peers 不该被写入：%d 条 %v", n, bPeers.List())
	}
	if n := len(aPeers.List()); n != 0 {
		t.Fatalf("被拒时发起方也不该写记录：%d 条 %v", n, aPeers.List())
	}
	if !strings.Contains(logBuf.String(), "配对被拒：本机操作权限为禁止") {
		t.Fatalf("应有可读的 warn 日志：%q", logBuf.String())
	}
}
