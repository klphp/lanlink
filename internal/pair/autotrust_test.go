package pair

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// startPairingFor 起一个只跑配对端口（含 trust 握手）的服务端，返回身份、配对表、服务端与地址。
func startPairingFor(t *testing.T, name string, trustPort int) (*Identity, *Peers, *Pairing, string) {
	t.Helper()
	dir := t.TempDir()
	ident, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	peers, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	p := NewPairing(ident, peers, PairingOptions{Name: name, Port: -1, TrustPort: trustPort})
	if err := p.Start(); err != nil {
		t.Fatalf("pairing start: %v", err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return ident, peers, p, net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port()))
}

// 首次见面：两边 peers.json 都由空变成有对方，且记的是对方真公钥（TOFU）。
func TestAutoTrustFirstMeet(t *testing.T) {
	bID, bPeers, _, bAddr := startPairingFor(t, "B", 50001)
	aID, aPeers, _, _ := startPairingFor(t, "A", 50002)
	at := NewAutoTrust(aID, aPeers, AutoTrustOptions{Name: "A", TrustPort: 50002})

	peer, added, err := at.TrustOnce(context.Background(), bAddr, "")
	if err != nil {
		t.Fatalf("trust: %v", err)
	}
	if !added {
		t.Fatal("首次见面应当是新写入")
	}
	if peer.ID != bID.ID || peer.Name != "B" {
		t.Fatalf("对方记录不对：%+v", peer)
	}
	if peer.Addr != "127.0.0.1:50001" {
		t.Fatalf("对方可信通道地址应取响应里的 TrustPort：%q", peer.Addr)
	}
	if !aPeers.IsPaired(bID.ID) {
		t.Fatal("A 侧应已写入 B")
	}
	if !bPeers.IsPaired(aID.ID) {
		t.Fatal("B 侧应已写入 A")
	}
	gotA, _ := bPeers.Get(aID.ID)
	if gotA.Addr != "127.0.0.1:50002" {
		t.Fatalf("B 侧记的 A 地址不对：%q", gotA.Addr)
	}
	if gotA.Source != SourceAuto || peer.Source != SourceAuto {
		t.Fatalf("source 应为 auto：%q / %q", gotA.Source, peer.Source)
	}
	// B 侧记的 A 公钥必须是 A 的真公钥（从 TLS 客户端证书取的）。
	aKey, err := gotA.Key()
	if err != nil {
		t.Fatalf("A 公钥不合法：%v", err)
	}
	if !aKey.Equal(aID.PublicKey) {
		t.Fatal("B 侧记的 A 公钥不是 A 的真公钥")
	}
}

// 已经 trust 过的设备再握手：不报错、added=false、不改 PairedAt。
func TestAutoTrustIdempotent(t *testing.T) {
	bID, _, _, bAddr := startPairingFor(t, "B", 50001)
	aID, aPeers, _, _ := startPairingFor(t, "A", 50002)
	at := NewAutoTrust(aID, aPeers, AutoTrustOptions{Name: "A", TrustPort: 50002})
	if _, _, err := at.TrustOnce(context.Background(), bAddr, ""); err != nil {
		t.Fatalf("trust: %v", err)
	}
	before, _ := aPeers.Get(bID.ID)
	_, added, err := at.TrustOnce(context.Background(), bAddr, "")
	if err != nil || added {
		t.Fatalf("第二次应为 added=false 无错：added=%v err=%v", added, err)
	}
	after, _ := aPeers.Get(bID.ID)
	if !after.PairedAt.Equal(before.PairedAt) {
		t.Fatal("PairedAt 不该被改写")
	}
}

// 同一个设备 ID 换了一把公钥：拒绝、带失败原因、原记录与其公钥原地不动。
func TestAutoTrustKeyChangeRejected(t *testing.T) {
	bID, bPeers, _, bAddr := startPairingFor(t, "B", 50001)
	aID, aPeers, _, _ := startPairingFor(t, "A", 50002)
	at := NewAutoTrust(aID, aPeers, AutoTrustOptions{Name: "A", TrustPort: 50002})
	if _, _, err := at.TrustOnce(context.Background(), bAddr, ""); err != nil {
		t.Fatalf("trust: %v", err)
	}
	if !bPeers.IsPaired(aID.ID) {
		t.Fatal("B 侧应已信任 A")
	}
	// 冒名者：同一个 ID、换一把新私钥去和 B 握手。
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	fake := &Identity{ID: aID.ID, PublicKey: pub, PrivateKey: priv, CreatedAt: time.Now().UTC()}
	fakePeers, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = TrustAt(context.Background(), bAddr, fake, fakePeers, "A", 50009, 0, "")
	if err == nil {
		t.Fatal("同 ID 换公钥应当被拒")
	}
	if !errors.Is(err, ErrPairRemote) {
		t.Fatalf("错误应为 remote error：%v", err)
	}
	if fakePeers.IsPaired(bID.ID) {
		t.Fatal("冒名者不该被写进对端记录")
	}
	got, ok := bPeers.Get(aID.ID)
	if !ok {
		t.Fatal("原记录不该被删")
	}
	if got.PubKey == base64.StdEncoding.EncodeToString(pub) {
		t.Fatal("原记录的公钥被冒名者覆盖了")
	}
	if got.PubKey != base64.StdEncoding.EncodeToString(aID.PublicKey) {
		t.Fatal("原记录的公钥变了")
	}
	if got.Addr != "127.0.0.1:50002" {
		t.Fatalf("原地址被改：%q", got.Addr)
	}
	_ = bID
}

// 信任之后仍走 TLS 校验：未配对的第三方连可信通道必被拒（TLS 层）。
func TestTrustedStillTLSVerified(t *testing.T) {
	idA, pA, sA, idB, pB, _ := twoNodes(t)
	// 只有 B 信任 A（B 侧表里有 A），A 的表里没有 B → B 连 A 应被 A 拒。
	if err := pB.Add(Peer{ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey)}); err != nil {
		t.Fatal(err)
	}
	serverPeer := Peer{ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := Ping(ctx, fmt.Sprintf("127.0.0.1:%d", sA.Port()), idB, serverPeer); err == nil {
		t.Fatal("未配对的客户端不该通过可信通道 TLS 校验")
	}
	_ = pA
}

// 防自连 + 不把连不上的设备写进记录。
func TestAutoTrustSkipsSelfAndRepeat(t *testing.T) {
	ident, peers, _, _ := startPairingFor(t, "A", 50002)
	at := NewAutoTrust(ident, peers, AutoTrustOptions{Name: "A", TrustPort: 50002, Retry: 10 * time.Millisecond})
	at.Consider(context.Background(), ident.ID, "A", "127.0.0.1", 47532)
	time.Sleep(60 * time.Millisecond)
	if len(peers.List()) != 0 {
		t.Fatalf("不该把自己写进 peers：%v", peers.List())
	}
	at.Consider(context.Background(), "someone", "X", "127.0.0.1", 1)
	time.Sleep(120 * time.Millisecond)
	if len(peers.List()) != 0 {
		t.Fatalf("连不上不该写记录：%v", peers.List())
	}
	// 重试间隔内重复 Consider 不再发第一轮之外的新尝试：不断言内部计数，只断言不 panic 不写。
	at.Consider(context.Background(), "someone", "X", "127.0.0.1", 1)
	time.Sleep(30 * time.Millisecond)
}

// 本机操作权限 = 禁止时：自动信任握手被拒（回 err.pair.permissionDenied），
// 本机 peers.json 条数不增（静默成功算失败）。
func TestAutoTrustDeniedByOpPermission(t *testing.T) {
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
		Name: "B", Port: -1, TrustPort: 50001, Logger: logger,
		OpPerm: func() string { return "deny" },
	})
	if err := bp.Start(); err != nil {
		t.Fatalf("pairing start: %v", err)
	}
	t.Cleanup(func() { _ = bp.Close() })
	bAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(bp.Port()))

	aID, aPeers, _, _ := startPairingFor(t, "A", 50002)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, err = TrustAt(ctx, bAddr, aID, aPeers, "A", 50002, 0, "")
	if err == nil {
		t.Fatal("本机操作权限为禁止时信任握手应当被拒，不能静默成功")
	}
	if !strings.Contains(err.Error(), "err.pair.permissionDenied") {
		t.Fatalf("拒绝原因应带 err.pair.permissionDenied：%v", err)
	}
	if !errors.Is(err, ErrPairPermissionDenied) {
		t.Fatalf("拒绝原因应为 ErrPairPermissionDenied（errors.Is，错误码键名裸值）：%v", err)
	}
	if n := len(bPeers.List()); n != 0 {
		t.Fatalf("deny 时本机 peers 不该被写入：%d 条 %v", n, bPeers.List())
	}
	if n := len(aPeers.List()); n != 0 {
		t.Fatalf("握手被拒时发起方也不该写记录：%d 条 %v", n, aPeers.List())
	}
	if !strings.Contains(logBuf.String(), "自动信任被拒：本机操作权限为禁止") {
		t.Fatalf("应有可读的 warn 日志：%q", logBuf.String())
	}
}

// wantID 不符（发现记录说是一台、应答的是另一台）→ 拒绝，不写记录。
func TestAutoTrustIDMismatchRejected(t *testing.T) {
	_, _, _, bAddr := startPairingFor(t, "B", 50001)
	// A 只需要身份与 peers，不用起自己的配对服务端。
	aDir := t.TempDir()
	aID, err := LoadOrCreateIdentity(aDir)
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	aPeers, err := OpenPeers(aDir)
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	at := NewAutoTrust(aID, aPeers, AutoTrustOptions{Name: "A", TrustPort: 50002})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, _, err = at.TrustOnce(ctx, bAddr, "not-the-same-id")
	if !errors.Is(err, ErrPairRemote) {
		t.Fatalf("应报 id 不一致：%v", err)
	}
	// B 侧已经信任了 A（握手已到 B），但 A 侧不写这条记录。
	if aPeers.IsPaired("not-the-same-id") {
		t.Fatal("A 侧不该按错误的 id 写记录")
	}
}

// peers.json 旧文件（没有 source 字段）仍能读，写入不丢旧条目。
func TestPeersLegacyFileStillReadable(t *testing.T) {
	dir := t.TempDir()
	ident, _ := LoadOrCreateIdentity(dir)
	pub := base64.StdEncoding.EncodeToString(ident.PublicKey)
	legacy := `{"peers":[{"id":"old-1","name":"Old","pubKey":"` + pub + `","addr":"127.0.0.1:47531","pairedAt":"2026-01-01T00:00:00Z"}]}`
	if err := writeFileAtomic(filepath.Join(dir, "peers.json"), []byte(legacy)); err != nil {
		t.Fatal(err)
	}
	peers, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("旧文件应能读：%v", err)
	}
	if !peers.IsPaired("old-1") {
		t.Fatal("旧条目丢了")
	}
	// 新写入不覆盖旧条目。
	if _, err := peers.Trust(Peer{ID: "new-1", Name: "New", PubKey: pub}); err != nil {
		t.Fatalf("trust: %v", err)
	}
	if !peers.IsPaired("old-1") || !peers.IsPaired("new-1") {
		t.Fatal("新旧条目应共存")
	}
}
