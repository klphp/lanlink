package pair

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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

	v := NewVerifier(client, nil, nil)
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
	fake := NewVerifier(client, nil, nil)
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
	// 没有配对端口（对方配对服务没起来）无从校验：按旧行为放行并标未校验，
	// 不能把这类设备整批踢出发现列表。
	if !v.Allow("x-no-pport", "127.0.0.1", 47531, 0) {
		t.Fatal("没有配对端口应按旧行为放行（未校验）")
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

// waitAllow 轮询直到 Allow 返回 true 或超时。
func waitAllow(v *Verifier, id, addr string, port, pport int, wait time.Duration) bool {
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if v.Allow(id, addr, port, pport) {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return v.Allow(id, addr, port, pport)
}

// 已配对 id 的公钥是身份锚：冒充者广播该 id + 自己的配对端口、用自己的证书
// 应答 identify，必须被拒（peer 记录里的公钥对不上）。
func TestVerifierRejectsImpostorForPairedID(t *testing.T) {
	real, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "real"))
	if err != nil {
		t.Fatalf("真机身份：%v", err)
	}
	impostor, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "impostor"))
	if err != nil {
		t.Fatalf("冒充者身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	// 冒充者用自己的证书起一个配对端口，但广播真机的 id。
	p := NewPairing(impostor, nil, PairingOptions{Name: "impostor"})
	if err := p.Start(); err != nil {
		t.Fatalf("启动：%v", err)
	}
	defer p.Close()

	// peers.json 里已配对的是 real 的 id + real 的公钥。
	ps, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("打开 peers：%v", err)
	}
	if err := ps.Add(Peer{ID: real.ID, Name: "real", PubKey: encodePub(real.PublicKey), Addr: "10.0.0.1:47531"}); err != nil {
		t.Fatalf("写 peers：%v", err)
	}

	v := NewVerifier(client, ps, nil)
	pport := p.Port()
	// 冒充者的应答里 id 是 impostor.ID，广播的 id 是 real.ID → id 就不符；
	// 为了单独验「公钥锚」这条，这里让冒充者的配对服务以 real.ID 应答不现实，
	// 所以断言两条都守得住：id 不符被拒。
	if waitAllow(v, real.ID, "127.0.0.1", 47531, pport, 3*time.Second) {
		t.Fatal("冒充者（应答 id 与广播 id 不符）不应放行")
	}
	// 反过来：同一台设备（id 对得上、公钥也对得上）应能通过并写进 ok 表。
	realSrv := NewPairing(real, nil, PairingOptions{Name: "real"})
	if err := realSrv.Start(); err != nil {
		t.Fatalf("启动真机：%v", err)
	}
	defer realSrv.Close()
	v2 := NewVerifier(client, ps, nil)
	if !waitAllow(v2, real.ID, "127.0.0.1", 47531, realSrv.Port(), 5*time.Second) {
		t.Fatal("公钥与配对记录一致的真机应放行")
	}
	if _, _, ok := v2.Lookup(real.ID); !ok {
		t.Fatal("放行后 Lookup 应能查到")
	}
}

// 未配对的 id（TOFU 新设备）只做自洽校验，不能被公钥锚堵死。
func TestVerifierPairedKeyAnchorRejectsWrongKey(t *testing.T) {
	real, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "real"))
	if err != nil {
		t.Fatalf("真机身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	srv := NewPairing(real, nil, PairingOptions{Name: "real"})
	if err := srv.Start(); err != nil {
		t.Fatalf("启动：%v", err)
	}
	defer srv.Close()

	// peers.json 里有同名 id，但记的是另一把公钥（模拟被改过 / 冒充者先入）。
	other, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "other"))
	if err != nil {
		t.Fatalf("另一身份：%v", err)
	}
	ps, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("打开 peers：%v", err)
	}
	if err := ps.Add(Peer{ID: real.ID, Name: "real", PubKey: encodePub(other.PublicKey), Addr: "10.0.0.1:47531"}); err != nil {
		t.Fatalf("写 peers：%v", err)
	}
	v := NewVerifier(client, ps, nil)
	if waitAllow(v, real.ID, "127.0.0.1", 47531, srv.Port(), 3*time.Second) {
		t.Fatal("公钥与配对记录不一致必须拒绝（疑似冒充）")
	}
	if _, _, ok := v.Lookup(real.ID); ok {
		t.Fatal("被拒的条目不应出现在已校验表里")
	}
}

// 旧版本不认 identify（回 unknown op）：降级放行并记 warn，不能永久踢出列表。
func TestVerifierDegradesWhenIdentifyUnsupported(t *testing.T) {
	srvIdent, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "srv"))
	if err != nil {
		t.Fatalf("服务端身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	cert, err := selfSignedCert(srvIdent, time.Now())
	if err != nil {
		t.Fatalf("服务端证书：%v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听：%v", err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				tc := tls.Server(c, &tls.Config{
					Certificates: []tls.Certificate{cert},
					ClientAuth:   tls.RequireAnyClientCert,
					MinVersion:   tls.VersionTLS13,
				})
				_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
				if err := tc.Handshake(); err != nil {
					return
				}
				buf := make([]byte, 4096)
				_, _ = tc.Read(buf)
				_, _ = tc.Write([]byte(`{"ok":false,"code":"err.pair.badCode","error":"unknown op: identify"}` + "\n"))
			}(c)
		}
	}()
	port := ln.Addr().(*net.TCPAddr).Port

	v := NewVerifier(client, nil, nil)
	if v.Allow("old-device", "127.0.0.1", 47531, port) {
		t.Fatal("首次见到不应立即放行（后台校验还没回来）")
	}
	if !waitAllow(v, "old-device", "127.0.0.1", 47531, port, 4*time.Second) {
		t.Fatal("旧版本不认 identify 应降级放行")
	}
	// 降级放行后 Lookup 应能拿到广播里给的可信端口。
	host, tp, ok := v.Lookup("old-device")
	if !ok || host != "127.0.0.1" || tp != 47531 {
		t.Fatalf("降级放行后 Lookup 得 %s:%d ok=%v（应为 127.0.0.1:47531）", host, tp, ok)
	}
}

// 缓存命中必须广播三元组完全一致：同 id 换 host 或换端口要重新校验才放行。
func TestVerifierCacheKeyedByFullTriple(t *testing.T) {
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
	pport := p.Port()

	v := NewVerifier(client, nil, nil)
	if !waitAllow(v, ident.ID, "127.0.0.1", 0, pport, 5*time.Second) {
		t.Fatal("首次应校验后放行")
	}
	if !v.Allow(ident.ID, "127.0.0.1", 0, pport) {
		t.Fatal("同三元组应直接命中缓存")
	}
	// 换 host：必须重新校验（本次返回 false）。
	if v.Allow(ident.ID, "10.9.9.9", 0, pport) {
		t.Fatal("换 host 后不应直接放行（要重新校验）")
	}
	// 换端口：同样要重新校验。
	if v.Allow(ident.ID, "127.0.0.1", 0, pport+1) {
		t.Fatal("换 port 后不应直接放行（要重新校验）")
	}
	// 旧条已被淘汰：Lookup 不能拿旧地址当凭据放行出站连接。
	if _, _, ok := v.Lookup(ident.ID); ok {
		t.Fatal("三元组不匹配后旧条应被淘汰")
	}
}

// lockedBuf 并发安全日志缓冲：校验在后台 goroutine 写日志，测试线程读它。
type lockedBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// newLogCapture 返回一个把日志写进缓冲的 logger，用于断言 warn 文案。
func newLogCapture() (*slog.Logger, *lockedBuf) {
	buf := &lockedBuf{}
	h := slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})
	return slog.New(h), buf
}

// 已配对 id 声明 pport=0：不得降级放行（否则绕过公钥锚冒充已配对设备）。
func TestVerifierPairedNoPairPortNotDegraded(t *testing.T) {
	real, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "real"))
	if err != nil {
		t.Fatalf("身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	ps, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("打开 peers：%v", err)
	}
	if err := ps.Add(Peer{ID: real.ID, Name: "real", PubKey: encodePub(real.PublicKey), Addr: "10.0.0.1:47531"}); err != nil {
		t.Fatalf("写 peers：%v", err)
	}
	lg, buf := newLogCapture()
	v := NewVerifier(client, ps, lg)

	if v.Allow(real.ID, "127.0.0.1", 47531, 0) {
		t.Fatal("已配对 id 且 pport=0 不应放行")
	}
	if _, _, ok := v.Lookup(real.ID); ok {
		t.Fatal("已配对 id 的 pport=0 条目不应进 ok 表")
	}
	if !strings.Contains(buf.String(), "已配对设备未广播配对端口") {
		t.Fatalf("warn 文案未命中，日志：%s", buf.String())
	}
	// 未配对的新设备同样条件仍要降级放行（TOFU 不被堵死）。
	ps2, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("打开 peers2：%v", err)
	}
	v2 := NewVerifier(client, ps2, nil)
	if !v2.Allow("x-no-pport-unpaired", "127.0.0.1", 47531, 0) {
		t.Fatal("未配对 id 的 pport=0 应降级放行")
	}
}

// 已配对 id 且对方答 unknown op（旧版本）：不得降级放行，条目丢弃并记 warn。
func TestVerifierPairedUnsupportedIdentifyNotDegraded(t *testing.T) {
	srvIdent, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "srv"))
	if err != nil {
		t.Fatalf("服务端身份：%v", err)
	}
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	port := startUnknownOpServer(t, srvIdent)

	ps, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("打开 peers：%v", err)
	}
	// 已配对记录：这个 id 是 peers.json 里的设备。
	if err := ps.Add(Peer{ID: srvIdent.ID, Name: "old-paired", PubKey: encodePub(srvIdent.PublicKey), Addr: "10.0.0.1:47531"}); err != nil {
		t.Fatalf("写 peers：%v", err)
	}
	lg, buf := newLogCapture()
	v := NewVerifier(client, ps, lg)
	if waitAllow(v, srvIdent.ID, "127.0.0.1", 47531, port, 3*time.Second) {
		t.Fatal("已配对 id 且对方不认 identify 不应降级放行")
	}
	if _, _, ok := v.Lookup(srvIdent.ID); ok {
		t.Fatal("已配对 id 降级条目不应进 ok 表")
	}
	if !strings.Contains(buf.String(), "已配对设备不支持身份校验") {
		t.Fatalf("warn 文案未命中，日志：%s", buf.String())
	}

	// 同一个旧版服务、未配对的新 id 仍要降级放行（现有行为不变）。
	v2 := NewVerifier(client, nil, nil)
	if waitAllow(v2, "old-unpaired", "127.0.0.1", 47531, port, 4*time.Second) {
		// 放行成功才算通过
	} else {
		t.Fatal("未配对 id 遇旧版本仍应降级放行")
	}
	if h, tp, ok := v2.Lookup("old-unpaired"); !ok || h != "127.0.0.1" || tp != 47531 {
		t.Fatalf("降级放行后 Lookup 得 %s:%d ok=%v", h, tp, ok)
	}
}

// startUnknownOpServer 起一个旧版本行为的配对端口：TLS 握手后回 unknown op: identify。
func startUnknownOpServer(t *testing.T, srvIdent *Identity) int {
	t.Helper()
	cert, err := selfSignedCert(srvIdent, time.Now())
	if err != nil {
		t.Fatalf("服务端证书：%v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听：%v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				tc := tls.Server(c, &tls.Config{
					Certificates: []tls.Certificate{cert},
					ClientAuth:   tls.RequireAnyClientCert,
					MinVersion:   tls.VersionTLS13,
				})
				_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
				if err := tc.Handshake(); err != nil {
					return
				}
				buf := make([]byte, 4096)
				_, _ = tc.Read(buf)
				_, _ = tc.Write([]byte(`{"ok":false,"code":"err.pair.badCode","error":"unknown op: identify"}` + "\n"))
			}(c)
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

// 身份校验失败（连不上 / 超时 / 读不到应答）必须在默认级别（Info）留下痕迹：
// 原先走 slog.Debug，线上日志里「设备一直不在表里」看不出任何原因。
// 删掉 Identify 失败分支里那行 Info（或把它降回 Debug），这条测试即变红。
func TestVerifierIdentifyFailLoggedAtInfo(t *testing.T) {
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	// 取一个没人监听的端口：identify 一定连不上（不是 ErrIdentifyMismatch），
	// 走的是「未通过，稍后重试」那条分支。
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("取端口：%v", err)
	}
	deadPort := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	buf := &lockedBuf{}
	// 特意用 Info 级（线上默认级别一致）：日志降回 Debug 这条就抓不到。
	logger := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	v := NewVerifier(client, nil, logger)

	const badID = "11111111-2222-4333-8444-555555555555"
	if v.Allow(badID, "127.0.0.1", 0, deadPort) {
		t.Fatal("首次见到不应放行")
	}
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(buf.String(), "身份校验未通过") {
		time.Sleep(30 * time.Millisecond)
	}
	out := buf.String()
	if !strings.Contains(out, "身份校验未通过") {
		t.Fatalf("失败路径应在 Info 级留一行，实际日志：\n%s", out)
	}
	if !strings.Contains(out, "level=INFO") {
		t.Fatalf("应为 Info 级日志，实际：\n%s", out)
	}
	if !strings.Contains(out, badID) || !strings.Contains(out, "127.0.0.1") {
		t.Fatalf("诊断行应带 peerID 与 addr，实际：\n%s", out)
	}
	// 失败要落进 failed：冷却期内再 Allow 仍 false（不重复发起连接）。
	if v.Allow(badID, "127.0.0.1", 0, deadPort) {
		t.Fatal("冷却期内不应放行")
	}
}

// failTTL 冷却分支原先静默 return false：补的 warn 要能看见，且同一 id
// 每分钟最多一条（限频）。去掉限频判断会打出 3 条；去掉日志则 0 条。
func TestVerifierFailCooldownWarnRateLimited(t *testing.T) {
	client, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "cli"))
	if err != nil {
		t.Fatalf("客户端身份：%v", err)
	}
	buf := &lockedBuf{}
	logger := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	v := NewVerifier(client, nil, logger)

	const id = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"
	t0 := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	cur := t0
	v.now = func() time.Time { return cur }
	v.failTTL = 3 * time.Minute // 拉长冷却窗口，单测限频本身

	v.mu.Lock()
	v.failed[id] = t0
	v.mu.Unlock()

	countWarn := func() int { return strings.Count(buf.String(), "冷却中") }
	check := func(offset time.Duration, wantLog int) {
		t.Helper()
		cur = t0.Add(offset)
		before := countWarn()
		if v.Allow(id, "127.0.0.1", 47531, 47532) {
			t.Fatalf("偏移 %v：冷却期内不应放行", offset)
		}
		got := countWarn() - before
		if got != wantLog {
			t.Fatalf("偏移 %v：期望冷却日志 %d 条，实得 %d 条；日志：\n%s",
				offset, wantLog, got, buf.String())
		}
	}
	check(10*time.Second, 1)  // 首条
	check(20*time.Second, 0)  // 分钟内不再刷
	check(70*time.Second, 1)  // 超过 1 分钟，再放一条
	check(100*time.Second, 0) // 仍未过 1 分钟
}
