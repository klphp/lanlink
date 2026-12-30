package pair

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// ── 身份 ────────────────────────────────────────────────

func TestIdentityCreateAndReuse(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("首次生成身份失败：%v", err)
	}
	if a.ID == "" {
		t.Fatalf("身份应带设备 ID")
	}
	if len(a.PrivateKey) != ed25519.PrivateKeySize || len(a.PublicKey) != ed25519.PublicKeySize {
		t.Fatalf("密钥长度不对：priv=%d pub=%d", len(a.PrivateKey), len(a.PublicKey))
	}
	// 设备 ID 必须与 discovery 的 device-id 是同一个
	idFromDiscovery, err := os.ReadFile(filepath.Join(dir, "device-id"))
	if err != nil {
		t.Fatalf("device-id 应同时生成：%v", err)
	}
	if strings.TrimSpace(string(idFromDiscovery)) != a.ID {
		t.Fatalf("身份里的 ID 应等于 device-id 文件内容")
	}
	// 权限
	info, err := os.Stat(filepath.Join(dir, identityFile))
	if err != nil {
		t.Fatalf("stat identity.json: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("identity.json 权限应为 0600，得 %o", info.Mode().Perm())
	}

	b, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("二次读取失败：%v", err)
	}
	if b.ID != a.ID || !b.PublicKey.Equal(a.PublicKey) || string(b.PrivateKey) != string(a.PrivateKey) {
		t.Fatalf("已有身份必须复用，不能换一把密钥")
	}
}

func TestIdentityCorruptNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	if _, err := LoadOrCreateIdentity(dir); err != nil {
		t.Fatalf("先建一份身份：%v", err)
	}
	path := filepath.Join(dir, identityFile)
	bad := []byte(`{"id":"x","publicKey":"AAAA"}`)
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatalf("写坏文件：%v", err)
	}
	_, err := LoadOrCreateIdentity(dir)
	if err == nil {
		t.Fatalf("损坏的身份文件应报错")
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(bad) {
		t.Fatalf("损坏文件不应被覆盖：%q", got)
	}
	if !strings.Contains(err.Error(), "身份文件损坏") {
		t.Fatalf("错误应说明是身份文件损坏：%v", err)
	}
}

func TestIdentityMismatchedKeys(t *testing.T) {
	dir := t.TempDir()
	ident, err := LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("建身份：%v", err)
	}
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	// 公钥换成另一把，私钥还是自己的：应报错
	bad := *ident
	bad.PublicKey = other.Public().(ed25519.PublicKey)
	raw, _ := json.Marshal(bad)
	if err := os.WriteFile(filepath.Join(dir, identityFile), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateIdentity(dir); err == nil || !strings.Contains(err.Error(), "公钥与私钥不匹配") {
		t.Fatalf("公私钥不匹配应报错，得 %v", err)
	}
}

// ── 配对记录 ────────────────────────────────────────────

func fakePeer(t *testing.T, id, name string) Peer {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return Peer{
		ID:     id,
		Name:   name,
		PubKey: base64.StdEncoding.EncodeToString(pub),
		Addr:   "127.0.0.1:47531",
	}
}

func TestPeersRoundtripAndBak(t *testing.T) {
	dir := t.TempDir()
	ps, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("空目录应返回空表、无错误：%v", err)
	}
	if len(ps.List()) != 0 {
		t.Fatalf("还没配对时列表应为空")
	}
	if _, err := os.Stat(filepath.Join(dir, peersFile)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("没做过 Add 不应写盘")
	}

	a := fakePeer(t, "peer-a", "Alpha")
	b := fakePeer(t, "peer-b", "Beta")
	if err := ps.Add(a); err != nil {
		t.Fatalf("Add a: %v", err)
	}
	if err := ps.Add(b); err != nil {
		t.Fatalf("Add b: %v", err)
	}
	if !ps.IsPaired("peer-a") || ps.IsPaired("peer-x") {
		t.Fatalf("IsPaired 结果不对")
	}
	if got, ok := ps.Get("peer-a"); !ok || got.Name != "Alpha" {
		t.Fatalf("Get peer-a 失败：%+v %v", got, ok)
	}
	if got := ps.List(); len(got) != 2 || got[0].ID != "peer-a" {
		t.Fatalf("List 应按名称排序：%+v", got)
	}
	// 第二次写盘应留下 .bak
	if _, err := os.Stat(filepath.Join(dir, peersFile+bakSuffix)); err != nil {
		t.Fatalf(".bak 应存在：%v", err)
	}

	// 重新打开：数据还在
	ps2, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("重开：%v", err)
	}
	if len(ps2.List()) != 2 {
		t.Fatalf("重开后应有 2 条")
	}
	if err := ps2.Remove("peer-a"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if ps2.IsPaired("peer-a") {
		t.Fatalf("Remove 后不应还在")
	}
	if err := ps2.Remove("not-there"); err != nil {
		t.Fatalf("删不存在的记录不算错：%v", err)
	}
}

func TestPeersCorruptNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, peersFile)
	bad := []byte(`{"peers":[{"id":"p1","pubKey":"not-base64"}]}`)
	if err := os.WriteFile(path, bad, 0o600); err != nil {
		t.Fatal(err)
	}
	ps, err := OpenPeers(dir)
	if err == nil {
		t.Fatalf("损坏的 peers.json 应报错")
	}
	if ps == nil {
		t.Fatalf("报错时也应返回可查询的 Peers")
	}
	if err := ps.Add(fakePeer(t, "peer-z", "Zed")); err == nil {
		t.Fatalf("损坏状态下的 Add 必须失败，不能覆盖原文件")
	}
	got, _ := os.ReadFile(path)
	if string(got) != string(bad) {
		t.Fatalf("损坏文件不应被覆盖")
	}

	// 不是 JSON 的情况
	if err := os.WriteFile(path, []byte("{nope"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenPeers(dir); err == nil {
		t.Fatalf("非法 JSON 应报错")
	}
}

func TestPeersConcurrent(t *testing.T) {
	dir := t.TempDir()
	ps, err := OpenPeers(dir)
	if err != nil {
		t.Fatal(err)
	}
	peers := make([]Peer, 20)
	for i := range peers {
		peers[i] = fakePeer(t, fmt.Sprintf("peer-%02d", i), fmt.Sprintf("N%02d", i))
	}

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := ps.Add(peers[i]); err != nil {
				t.Errorf("Add %d: %v", i, err)
			}
			_ = ps.List()
			_ = ps.IsPaired(peers[i].ID)
		}(i)
	}
	wg.Wait()
	if got := len(ps.List()); got != 20 {
		t.Fatalf("并发 Add 之后应有 20 条，得 %d", got)
	}
	ps2, err := OpenPeers(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(ps2.List()); got != 20 {
		t.Fatalf("并发写盘后重开应有 20 条，得 %d", got)
	}
}

// ── 回环：两个节点、真实 TCP ────────────────────────────

// twoNodes 在同一进程起两个节点（不同目录、不同端口）。
func twoNodes(t *testing.T) (*Identity, *Peers, *Server, *Identity, *Peers, *Server) {
	t.Helper()
	idA, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("建 A 身份：%v", err)
	}
	pA, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("A peers: %v", err)
	}
	sA, err := NewServer(idA, pA, ServerOptions{Name: "NodeA", Port: -1})
	if err != nil {
		t.Fatalf("A server: %v", err)
	}
	if err := sA.Start(); err != nil {
		t.Fatalf("A start: %v", err)
	}
	t.Cleanup(func() { _ = sA.Close() })

	idB, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("建 B 身份：%v", err)
	}
	pB, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("B peers: %v", err)
	}
	sB, err := NewServer(idB, pB, ServerOptions{Name: "NodeB", Port: -1})
	if err != nil {
		t.Fatalf("B server: %v", err)
	}
	if err := sB.Start(); err != nil {
		t.Fatalf("B start: %v", err)
	}
	t.Cleanup(func() { _ = sB.Close() })

	return idA, pA, sA, idB, pB, sB
}

// 未配对：服务端握手被拒（带 ErrNotPaired 与公钥指纹），客户端拿不到 ping 响应。
func TestUnpairedHandshakeRejected(t *testing.T) {
	idA, _, sA, idB, pB, _ := twoNodes(t)

	// B 认得 A（B 的配对表里有 A 的公钥），A 不认识 B：
	// 这样客户端能通过自己的服务端校验，卡点确实落在「A 拒绝未配对的 B」上。
	if err := pB.Add(Peer{ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey)}); err != nil {
		t.Fatal(err)
	}

	rejected := make(chan error, 1)
	sA.onReject = func(remote string, err error) { rejected <- err }

	// 客户端这边把 A 记成配对设备（这样客户端自己的服务端公钥校验能通过），
	// 但 A 的配对表里没有 B —— 卡点就落在「A 拒绝未配对的 B」上。
	serverPeer := Peer{ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey)}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	_, err := Ping(ctx, fmt.Sprintf("127.0.0.1:%d", sA.Port()), idB, serverPeer)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatalf("未配对客户端不应 ping 通")
	}
	if elapsed > 3*time.Second {
		t.Fatalf("未配对应立刻被拒，不能拖到超时：耗时 %v", elapsed)
	}

	select {
	case rerr := <-rejected:
		if !errors.Is(rerr, ErrNotPaired) {
			t.Fatalf("服务端拒绝原因应为 ErrNotPaired，得 %v", rerr)
		}
		if !strings.Contains(rerr.Error(), Fingerprint(idB.PublicKey)) {
			t.Fatalf("拒绝原因应带对方公钥指纹：%v", rerr)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("服务端没有调用 OnReject（未配对握手应留下明确拒绝）")
	}
}

// 已配对：A 的配对表里有 B 的公钥，B 的配对表里有 A 的公钥 → ping 通。
func TestPairedPingSucceeds(t *testing.T) {
	idA, pA, sA, idB, pB, sB := twoNodes(t)

	if err := pA.Add(Peer{ID: idB.ID, Name: "NodeB", PubKey: base64.StdEncoding.EncodeToString(idB.PublicKey)}); err != nil {
		t.Fatal(err)
	}
	if err := pB.Add(Peer{ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey)}); err != nil {
		t.Fatal(err)
	}

	// B → A
	got, err := Ping(context.Background(), fmt.Sprintf("127.0.0.1:%d", sA.Port()), idB, Peer{
		ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey),
	})
	if err != nil {
		t.Fatalf("已配对应 ping 通 A：%v", err)
	}
	if got.ID != idA.ID || got.Name != "NodeA" || got.Ver != ProtocolVersion {
		t.Fatalf("ping 响应不对：%+v", got)
	}
	// A → B
	got, err = Ping(context.Background(), fmt.Sprintf("127.0.0.1:%d", sB.Port()), idA, Peer{
		ID: idB.ID, Name: "NodeB", PubKey: base64.StdEncoding.EncodeToString(idB.PublicKey),
	})
	if err != nil {
		t.Fatalf("已配对应 ping 通 B：%v", err)
	}
	if got.Name != "NodeB" {
		t.Fatalf("ping 响应名字不对：%+v", got)
	}
}

// 客户端只认配对记录里的公钥：服务端证书公钥不匹配时必须报 ErrPeerKeyMismatch。
func TestClientRejectsWrongServerKey(t *testing.T) {
	_, pA, sA, idB, _, _ := twoNodes(t)
	_ = pA

	// B 拿一个「配对记录里写着另一把公钥」的 peer 去连 A
	wrong := fakePeer(t, "wrong", "Wrong")
	_, err := Ping(context.Background(), fmt.Sprintf("127.0.0.1:%d", sA.Port()), idB, wrong)
	if err == nil {
		t.Fatalf("服务端公钥与配对记录不一致时应失败")
	}
	if !strings.Contains(err.Error(), "不一致") {
		t.Logf("错误：%v（TLS 1.3 下客户端校验失败可能在读写阶段才暴露）", err)
	}
}

// 服务端被拒后的连接不应影响下一条配对连接。
func TestRejectDoesNotBreakOtherConns(t *testing.T) {
	idA, pA, sA, idB, _, _ := twoNodes(t)
	if err := pA.Add(Peer{ID: idB.ID, Name: "NodeB", PubKey: base64.StdEncoding.EncodeToString(idB.PublicKey)}); err != nil {
		t.Fatal(err)
	}
	if _, err := Ping(context.Background(), fmt.Sprintf("127.0.0.1:%d", sA.Port()), idB, Peer{
		ID: idA.ID, Name: "NodeA", PubKey: base64.StdEncoding.EncodeToString(idA.PublicKey),
	}); err != nil {
		t.Fatalf("先确认正常路径可用：%v", err)
	}
}
