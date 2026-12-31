package pair

import (
	"context"
	"errors"
	"net"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// 身份查询：id 对得上才通过，id 不符或版本不符一律报 ErrIdentifyMismatch。
func TestIdentifyChecksID(t *testing.T) {
	ident, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "srv"))
	if err != nil {
		t.Fatalf("服务端身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	p := NewPairing(ident, nil, PairingOptions{Name: "srv"})
	if err := p.Start(); err != nil {
		t.Fatalf("启动配对端口：%v", err)
	}
	defer p.Close()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(p.Port()))

	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	res, err := Identify(ctx, addr, ident.ID, client)
	if err != nil {
		t.Fatalf("identify 应通过：%v", err)
	}
	if res.ID != ident.ID || res.PairPort != p.Port() || res.TrustPort <= 0 {
		t.Fatalf("应答内容不对：%+v（want id=%s pairPort=%d）", res, ident.ID, p.Port())
	}

	// id 对不上（伪造/过期广播）必须拒。
	if _, err := Identify(ctx, addr, "some-other-id", client); !errors.Is(err, ErrIdentifyMismatch) {
		t.Fatalf("id 不符应回 ErrIdentifyMismatch，得 %v", err)
	}
}

// Verifier：首次见到只发起后台校验、本次不放行；校验通过后放行并能查到实际端口。
func TestVerifierAllowAfterIdentify(t *testing.T) {
	ident, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "srv"))
	if err != nil {
		t.Fatalf("服务端身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	p := NewPairing(ident, nil, PairingOptions{Name: "srv"})
	if err := p.Start(); err != nil {
		t.Fatalf("启动：%v", err)
	}
	defer p.Close()

	v := NewVerifier(client, nil)
	pport := p.Port()
	if v.Allow(ident.ID, "127.0.0.1", 0, pport) {
		t.Fatal("首次见到不应直接放行（还没做身份校验）")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if v.Allow(ident.ID, "127.0.0.1", 0, pport) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !v.Allow(ident.ID, "127.0.0.1", 0, pport) {
		t.Fatal("身份校验通过后应放行")
	}
	host, port, ok := v.Lookup(ident.ID)
	if !ok || host != "127.0.0.1" || port != DefaultPort {
		t.Fatalf("Lookup 拿到 %s:%d ok=%v（应回退到广播端口）", host, port, ok)
	}
	if v.PairPort(ident.ID) != pport {
		t.Fatalf("PairPort 应为实际端口 %d，得 %d", pport, v.PairPort(ident.ID))
	}

	// 冒充：广播里的 id 用另一个 id（对端会答它自己的真实 id），不放行。
	fake := NewVerifier(client, nil)
	if fake.Allow("not-the-real-id", "127.0.0.1", 0, pport) {
		t.Fatal("首次不应放行")
	}
	time.Sleep(400 * time.Millisecond)
	if fake.Allow("not-the-real-id", "127.0.0.1", 0, pport) {
		t.Fatal("id 对不上必须一直不放行")
	}

	// 自连：自己的 id 直接拒。
	if v.Allow(client.ID, "127.0.0.1", 0, pport) {
		t.Fatal("不应把自己的广播放进设备表")
	}
	// 没有配对端口无从校验，也不放行。
	if v.Allow("x", "127.0.0.1", 0, 0) {
		t.Fatal("没有配对端口不应放行")
	}
}

// 出站解析：发现列表里的实际端口优先于 peers.json 保存的旧地址，找不到才回退。
func TestResolveTrustAddrPrefersDiscovery(t *testing.T) {
	defer SetDiscoveryResolver(nil)
	peer := Peer{ID: "dev-a", Addr: "10.0.0.9:47531"}

	SetDiscoveryResolver(nil)
	if got := ResolveTrustAddr(peer); got != "10.0.0.9:47531" {
		t.Fatalf("无发现结果应回退记录地址，得 %s", got)
	}
	SetDiscoveryResolver(func(id string) (string, int, bool) {
		if id == "dev-a" {
			return "192.168.0.7", 51234, true
		}
		return "", 0, false
	})
	if got := ResolveTrustAddr(peer); got != "192.168.0.7:51234" {
		t.Fatalf("应优先发现里的实际端口，得 %s", got)
	}
	// 端口 0 不许拿去连接。
	SetDiscoveryResolver(func(id string) (string, int, bool) { return "192.168.0.7", 0, true })
	if got := ResolveTrustAddr(peer); got != "10.0.0.9:47531" {
		t.Fatalf("发现端口为 0 时应回退记录地址，得 %s", got)
	}
}
