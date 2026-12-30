package services

import (
	"context"
	"strconv"
	"strings"
	"testing"

	"github.com/klphp/lanlink/internal/clipboard"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
)

// newPairingServiceNode 一个回环 service 节点：独立配置目录、身份、配对记录、
// 配对服务端与 LanlinkService（发现层故意给 nil，PairWith 走 pairAddr 覆盖）。
type pairingNode struct {
	svc      *LanlinkService
	ident    *pair.Identity
	peers    *pair.Peers
	pairing  *pair.Pairing
	trustSrv *pair.Server
}

func newPairingServiceNode(t *testing.T, name string) *pairingNode {
	t.Helper()
	dir := t.TempDir()
	st, err := settings.New(dir)
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	clip, err := clipboard.New(dir, settings.Default().ClipboardLimit)
	if err != nil {
		t.Fatalf("clipboard.New: %v", err)
	}
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("OpenPeers: %v", err)
	}
	pr := pair.NewPairing(ident, peers, pair.PairingOptions{Name: name, Port: -1})
	if err := pr.Start(); err != nil {
		t.Fatalf("启动配对服务失败：%v", err)
	}
	t.Cleanup(func() { _ = pr.Close() })
	srv, err := pair.NewServer(ident, peers, pair.ServerOptions{Name: name, Port: -1})
	if err != nil {
		t.Fatalf("创建可信通道失败：%v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("启动可信通道失败：%v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	svc := NewLanlinkService(st, nil, clip, nil, nil, peers)
	svc.AttachPairing(ident, pr, name)
	svc.pairAddr = "127.0.0.1:" + strconv.Itoa(pr.Port())
	return &pairingNode{svc: svc, ident: ident, peers: peers, pairing: pr, trustSrv: srv}
}

// TestServicePairingFlowStartPairWith 全流程：A 生成码 → B 用 A 的码配对 →
// B 侧记录里有 A、A 侧记录里有 B；MyDevice 能拿到本机 ID/名字/指纹。
func TestServicePairingFlowStartPairWith(t *testing.T) {
	a := newPairingServiceNode(t, "NodeA")
	b := newPairingServiceNode(t, "NodeB")

	code, expiresAt, err := a.svc.StartPairing()
	if err != nil {
		t.Fatalf("StartPairing: %v", err)
	}
	if len(code) != 6 || strings.TrimSpace(expiresAt) == "" {
		t.Fatalf("配对码或到期时间不对：code=%q expiresAt=%q", code, expiresAt)
	}

	// B 只知道 A 的 deviceID（界面从 ListDevices 里挑的），地址由发现层给；
	// 这里发现层为 nil，所以用 pairAddr 覆盖改成直连 A 的配对端口。
	b.svc.pairAddr = a.svc.pairAddr
	if err := b.svc.PairWith(code, a.ident.ID); err != nil {
		t.Fatalf("PairWith: %v", err)
	}

	if !b.peers.IsPaired(a.ident.ID) {
		t.Fatalf("B 的 peers 应有 A")
	}
	if !a.peers.IsPaired(b.ident.ID) {
		t.Fatalf("A 的 peers 应有 B")
	}

	me, err := a.svc.MyDevice()
	if err != nil {
		t.Fatalf("MyDevice: %v", err)
	}
	if me.ID != a.ident.ID || me.Name != "NodeA" || len(me.Fingerprint) != 64 {
		t.Fatalf("MyDevice 不对：%+v", me)
	}

	// 配对后 B 走可信通道 ping A 能通（用配对记录里的 A 地址）。
	gotA, ok := b.peers.Get(a.ident.ID)
	if !ok {
		t.Fatalf("B 侧应有 A 的配对记录")
	}
	gotA.Addr = "127.0.0.1:" + strconv.Itoa(a.trustSrv.Port())
	resp, err := pair.Call(context.Background(), gotA.Addr, b.ident, gotA, pair.Request{Op: "ping"})
	if err != nil || !resp.OK {
		t.Fatalf("配对后 B 调 A 应成功：resp=%+v err=%v", resp, err)
	}
}

// TestServicePairWithBadCode 码不对：返回 err.pair.badCode 原样（不静默）。
func TestServicePairWithBadCode(t *testing.T) {
	a := newPairingServiceNode(t, "NodeA")
	b := newPairingServiceNode(t, "NodeB")

	if _, _, err := a.svc.StartPairing(); err != nil {
		t.Fatal(err)
	}
	b.svc.pairAddr = a.svc.pairAddr
	err := b.svc.PairWith("000000", a.ident.ID)
	if err == nil {
		t.Fatalf("错码应报错")
	}
	if !strings.HasPrefix(err.Error(), "err.pair.badCode") {
		t.Fatalf("应返回 err.pair.badCode，得到：%v", err)
	}
	if a.peers.IsPaired(b.ident.ID) || b.peers.IsPaired(a.ident.ID) {
		t.Fatalf("错码不应写配对记录")
	}
}

// TestServicePairWithUnknownDevice 设备 ID 不在发现列表里（发现层为 nil）→
// err.lanlink.deviceNotFound。
func TestServicePairWithUnknownDevice(t *testing.T) {
	a := newPairingServiceNode(t, "NodeA")
	code, _, err := a.svc.StartPairing()
	if err != nil {
		t.Fatal(err)
	}
	b := newPairingServiceNode(t, "NodeB")
	b.svc.pairAddr = "" // 不走测试覆盖地址，让 PairWith 走发现层（此处为 nil）
	err = b.svc.PairWith(code, "device-not-in-discovery")
	if err == nil || !strings.HasPrefix(err.Error(), "err.lanlink.deviceNotFound") {
		t.Fatalf("应返回 err.lanlink.deviceNotFound，得到：%v", err)
	}
}

// TestServiceUnpair 从配对记录里删掉一台；再删一次报 err.pair.notPaired。
func TestServiceUnpair(t *testing.T) {
	a := newPairingServiceNode(t, "NodeA")
	b := newPairingServiceNode(t, "NodeB")

	code, _, err := a.svc.StartPairing()
	if err != nil {
		t.Fatal(err)
	}
	b.svc.pairAddr = a.svc.pairAddr
	if err := b.svc.PairWith(code, a.ident.ID); err != nil {
		t.Fatalf("PairWith: %v", err)
	}
	if err := b.svc.Unpair(a.ident.ID); err != nil {
		t.Fatalf("Unpair: %v", err)
	}
	if b.peers.IsPaired(a.ident.ID) {
		t.Fatalf("Unpair 后 B 不应再记着 A")
	}
	if err := b.svc.Unpair(a.ident.ID); err == nil || !strings.HasPrefix(err.Error(), "err.pair.notPaired") {
		t.Fatalf("重复 Unpair 应报 err.pair.notPaired，得到：%v", err)
	}
}

// TestServicePairingUnavailable 没挂配对服务（AttachPairing 没调）时，
// StartPairing 返回 err.pair.unavailable，不是假的成功。
func TestServicePairingUnavailable(t *testing.T) {
	svc := &LanlinkService{}
	if _, _, err := svc.StartPairing(); err == nil || !strings.HasPrefix(err.Error(), "err.pair.unavailable") {
		t.Fatalf("应对未挂配对服务的实例报 err.pair.unavailable，得到：%v", err)
	}
}
