package pair

import (
	"context"
	"encoding/base64"
	"errors"
	"net"
	"path/filepath"
	"sort"
	"strconv"
	"sync/atomic"
	"testing"
	"time"
)

// livenessFixture 起一台「对端」配对服务（只会答 identify），并给出本机身份、
// 配对记录表与一个可控时钟的 Liveness。
type livenessFixture struct {
	live    *Liveness
	peerID  string
	offset  *atomic.Int64 // 秒，加到真实时间上
	peerSrv *Pairing
}

func newLivenessFixture(t *testing.T, opts LivenessOptions, mutate func(p *Peer)) *livenessFixture {
	t.Helper()
	dirB := filepath.Join(t.TempDir(), "peer")
	identB, err := LoadOrCreateIdentity(dirB)
	if err != nil {
		t.Fatalf("对端身份：%v", err)
	}
	peerSrv := NewPairing(identB, nil, PairingOptions{Name: "nodeB", Port: -1})
	if err := peerSrv.Start(); err != nil {
		t.Fatalf("对端配对端口：%v", err)
	}
	t.Cleanup(func() { _ = peerSrv.Close() })

	dirA := filepath.Join(t.TempDir(), "self")
	identA, err := LoadOrCreateIdentity(dirA)
	if err != nil {
		t.Fatalf("本机身份：%v", err)
	}
	peersA, err := OpenPeers(dirA)
	if err != nil {
		t.Fatalf("配对记录表：%v", err)
	}
	record := Peer{
		ID:     identB.ID,
		Name:   "nodeB",
		PubKey: base64.StdEncoding.EncodeToString(identB.PublicKey),
		// 可信通道地址只有当主机来源；端口由 PairPortOf 给（与真机一致）。
		Addr: net.JoinHostPort("127.0.0.1", strconv.Itoa(DefaultPort)),
	}
	if mutate != nil {
		mutate(&record)
	}
	if err := peersA.Add(record); err != nil {
		t.Fatalf("写配对记录：%v", err)
	}

	var off atomic.Int64
	portOf := opts.PairPortOf
	if portOf == nil {
		portOf = func(id string) int { return peerSrv.Port() }
	}
	o := LivenessOptions{
		Log:        opts.Log,
		TTL:        opts.TTL,
		PairPortOf: portOf,
		OpPerm:     opts.OpPerm,
		Now:        func() time.Time { return time.Now().Add(time.Duration(off.Load()) * time.Second) },
	}
	l := NewLiveness(identA, peersA, o)
	return &livenessFixture{live: l, peerID: identB.ID, offset: &off, peerSrv: peerSrv}
}

// 已配对设备：发现表为空（没有任何 mDNS 条目）也能靠直连 identify 判为在线；
// TTL 过期后必须回到离线。
//
// 会红的改法：
//   - 删掉 Probe 里的 l.probeOne(ctx, p) 调用 → 第一次 Alive 就是 false；
//   - 删掉 Alive 里的 l.now().Sub(e.at) < l.ttl 判断（改成恒真）→ 时钟推过 TTL 后仍 true；
//   - 删掉 probeOne 里的公钥锚比对 → 下面「公钥不符的配对记录」用例变绿（本该 false）。
func TestLivenessProbeMarksPairedPeerAliveWithTTL(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{TTL: 60 * time.Second}, nil)
	id := f.peerID
	if f.live.Alive(id) {
		t.Fatal("探测前不应已算在线")
	}
	f.live.Probe(context.Background())
	if !f.live.Alive(id) {
		t.Fatal("identify 可达的已配对设备应判为在线")
	}
	// TTL 内仍然在线。
	f.offset.Add(30)
	if !f.live.Alive(id) {
		t.Fatal("TTL 未过（30s < 60s）应仍在线")
	}
	// 推过 TTL：变回离线。
	f.offset.Add(31)
	if f.live.Alive(id) {
		t.Fatal("TTL 过后应回到离线（61s > 60s）")
	}
}

// 公钥锚不放宽：配对记录里的公钥与对端实际公钥不一致时不认（视为冒充）。
func TestLivenessRejectsPubKeyMismatch(t *testing.T) {
	other, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "other"))
	if err != nil {
		t.Fatalf("干扰身份：%v", err)
	}
	f := newLivenessFixture(t, LivenessOptions{TTL: 60 * time.Second}, func(p *Peer) {
		p.PubKey = base64.StdEncoding.EncodeToString(other.PublicKey)
	})
	f.live.Probe(context.Background())
	if f.live.Alive(f.peerID) {
		t.Fatal("公钥与配对记录不符时不应判为在线")
	}
}

// 本机操作权限 = 禁止时整轮不探测（也不改任何状态）。
func TestLivenessSkippedWhenOpPermDeny(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{
		TTL:    60 * time.Second,
		OpPerm: func() string { return "deny" },
	}, nil)
	f.live.Probe(context.Background())
	if f.live.Alive(f.peerID) {
		t.Fatal("操作权限为禁止时不得因探测改变在线状态")
	}
	if got := len(f.live.alive); got != 0 {
		t.Fatalf("禁止时探测表应保持空，实际 %d 条", got)
	}
}

// 对端不可达（端口没在听）时不报在线，也不留脏记录。
func TestLivenessUnreachablePeerStaysOffline(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{TTL: 60 * time.Second}, nil)
	_ = f.peerSrv.Close() // 模拟对端关掉
	f.live.Probe(context.Background())
	if f.live.Alive(f.peerID) {
		t.Fatal("对端不可达时不应判为在线")
	}
	var keys []string
	for k := range f.live.alive {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if len(keys) != 0 {
		t.Fatalf("探测失败不应留下可达记录：%v", keys)
	}
}

// 三处配对端口来源（发现层 PairPortOf、peers.json 的 pairPort、上次探测
// 学到的）都没有时，不直接放弃，而是按顺序试两个候选端口：① peers.json 的
// addr 端口（47531），② DefaultPairingPort（47532）。候选都不通时不判在线、
// 不留可达记录（也不误报为冒名）。
func TestLivenessNoPairPortSourceTriesCandidatesOnly(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	}, nil)
	var dialed []string
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		dialed = append(dialed, addr)
		return IdentifyResult{}, errors.New("候选端口没人应答")
	}
	f.live.Probe(context.Background())
	if len(dialed) != 2 {
		t.Fatalf("应只试 2 个候选端口，实际 dial %d 次：%v", len(dialed), dialed)
	}
	if dialed[0] != "127.0.0.1:47531" || dialed[1] != net.JoinHostPort("127.0.0.1", strconv.Itoa(DefaultPairingPort)) {
		t.Fatalf("候选顺序应为 peers.json 的 addr 端口 → DefaultPairingPort，实际 %v", dialed)
	}
	if f.live.Alive(f.peerID) {
		t.Fatal("候选都不通时不应判为在线")
	}
	host, ports, ok := f.live.target(Peer{ID: f.peerID, Addr: "192.168.0.9:47531"})
	if !ok || host != "192.168.0.9" || len(ports) != 2 || ports[0] != 47531 || ports[1] != DefaultPairingPort {
		t.Fatalf("target 应给出 2 个候选端口，实际 host=%s ports=%v ok=%v", host, ports, ok)
	}
}

// P1-1 来源②：发现层没条目（mDNS 不通的现场）时，peers.json 里记下的
// pairPort 必须让第一轮就探对端口。删掉 target 里的 p.PairPort 分支 → 本轮
// 直接不探，calls=0、Alive=false。
func TestLivenessUsesPeerRecordedPairPortOnFirstProbe(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	}, nil)
	rec, ok := f.live.peers.Get(f.peerID)
	if !ok {
		t.Fatal("fixture 少了配对记录")
	}
	rec.PairPort = f.peerSrv.Port()
	if err := f.live.peers.Add(rec); err != nil {
		t.Fatalf("写带 pairPort 的记录：%v", err)
	}

	var calls atomic.Int32
	var dialed string
	base := f.live.identify
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		calls.Add(1)
		dialed = addr
		return base(ctx, addr, wantID, ident)
	}
	f.live.Probe(context.Background())
	if calls.Load() != 1 {
		t.Fatalf("应发起 1 次探测，实际 %d", calls.Load())
	}
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(f.peerSrv.Port())); dialed != want {
		t.Fatalf("应探 peers.json 里记的端口 %s，实际 %s", want, dialed)
	}
	if !f.live.Alive(f.peerID) {
		t.Fatal("探对端口后应判为在线")
	}
}

// P1-2：探测失败只清 at、保留学到的 pairPort。第二轮端口仍用学到的那个重试，
// 并能恢复在线。旧代码 drop 里 `delete(l.alive, id)`，第二轮 target 没端口可用
// 就返回 ok=false——第二轮根本不会再拨号（calls 停在 1）。
func TestLivenessKeepsLearnedPortAfterFailureAndRecovers(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	}, func(p *Peer) { p.PairPort = 0 })
	rec, ok := f.live.peers.Get(f.peerID)
	if !ok {
		t.Fatal("fixture 少了配对记录")
	}
	wantPort := f.peerSrv.Port()
	rec.PairPort = wantPort
	if err := f.live.peers.Add(rec); err != nil {
		t.Fatalf("写带 pairPort 的记录：%v", err)
	}

	var calls atomic.Int32
	var lastDialed string
	fail := atomic.Bool{}
	base := f.live.identify
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		calls.Add(1)
		lastDialed = addr
		if fail.Load() {
			return IdentifyResult{}, errors.New("对端临时不在线")
		}
		return base(ctx, addr, wantID, ident)
	}

	// 第一轮：成功，学到 pairPort。
	f.live.Probe(context.Background())
	if !f.live.Alive(f.peerID) {
		t.Fatal("第一轮应探测通过")
	}
	// 第二轮：对端临时不可达 → 标离线，但学到的端口不能丢。
	f.offset.Add(61)
	fail.Store(true)
	f.live.Probe(context.Background())
	if f.live.Alive(f.peerID) {
		t.Fatal("对端不可达后应标为离线")
	}
	f.live.mu.Lock()
	learned := f.live.alive[f.peerID].pairPort
	f.live.mu.Unlock()
	if learned != wantPort {
		t.Fatalf("探测失败后应保留学到的配对端口 %d，实际 %d", wantPort, learned)
	}
	// 第三轮：把 peers.json 里的 pairPort 抹掉（模拟旧记录 / 发现层仍无条目），
	// 只能靠「学到的端口」重试并恢复在线。
	rec.PairPort = 0
	if err := f.live.peers.Add(rec); err != nil {
		t.Fatalf("改写记录：%v", err)
	}
	fail.Store(false)
	f.live.Probe(context.Background())
	if calls.Load() != 3 {
		t.Fatalf("三轮各应拨号 1 次，实际 %d", calls.Load())
	}
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(wantPort)); lastDialed != want {
		t.Fatalf("恢复轮应仍用学到的端口 %s，实际 %s", want, lastDialed)
	}
	if !f.live.Alive(f.peerID) {
		t.Fatal("端口正确时应恢复在线")
	}
}

// P1-2 复用口径：探测成功学到的端口要进 liveEntry.pairPort，并在下一轮
// （发现层 PairPortOf 仍为 0、peers.json 没记端口时）被复用；TTL 过期后
// 记录不删，端口还在，所以 TTL 后重探仍能探对。
// 删掉 probeOne 里 liveEntry{pairPort: pp} 或 target 里 last 分支 → 第二轮
// 不拨号，Alive 为 false。
func TestLivenessReusesLearnedPairPortNextRound(t *testing.T) {
	var discovered atomic.Int32
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return int(discovered.Load()) },
	}, func(p *Peer) { p.PairPort = 0 })
	// 第一轮由发现层给端口（来源①）。
	discovered.Store(int32(f.peerSrv.Port()))

	var calls atomic.Int32
	var lastDialed string
	base := f.live.identify
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		calls.Add(1)
		lastDialed = addr
		return base(ctx, addr, wantID, ident)
	}
	f.live.Probe(context.Background())
	if !f.live.Alive(f.peerID) {
		t.Fatal("第一轮应探测通过")
	}
	f.live.mu.Lock()
	learned := f.live.alive[f.peerID].pairPort
	f.live.mu.Unlock()
	if learned <= 0 {
		t.Fatal("探测成功应记下 pairPort")
	}
	// 第二轮：发现层条目消失（0），peers.json 也没记端口，只能靠学到的。
	discovered.Store(0)
	f.offset.Add(61)
	f.live.Probe(context.Background())
	if calls.Load() != 2 {
		t.Fatalf("第二轮应再拨号 1 次，实际 %d", calls.Load())
	}
	if want := net.JoinHostPort("127.0.0.1", strconv.Itoa(learned)); lastDialed != want {
		t.Fatalf("第二轮应复用学到的端口 %s，实际 %s", want, lastDialed)
	}
	if !f.live.Alive(f.peerID) {
		t.Fatal("TTL 后重探成功应回到在线")
	}
}

// TOFU 自动信任后，peers.json 里必须记下对方的配对端口：mDNS 收不到应答时
// 存活探测只有靠这里（target 三处来源之第二处）才能探到这台。
//
// 会红的改法：
//   - TrustAt 写 Peer 时把 PairPort 去掉 → A 侧记录 pairPort=0，target 返回 ok=false，Probe 后仍离线；
//   - TrustAt 请求里不带 PairPort 或 serveTrust 不写 req.PairPort → B 侧记的 A 的 pairPort=0；
//   - serveTrust 响应不回 PairPort → A 侧记不到 B 的实际配对端口（实际测得的端口对不上）。
func TestAutoTrustRecordsPairPortForLiveness(t *testing.T) {
	bID, bPeers, bSrv, bAddr := startPairingFor(t, "B", 50001)
	aID, aPeers, _, _ := startPairingFor(t, "A", 50002)
	aPairPort := 57777
	at := NewAutoTrust(aID, aPeers, AutoTrustOptions{Name: "A", TrustPort: 50002, PairPort: aPairPort})
	if _, _, err := at.TrustOnce(context.Background(), bAddr, bID.ID); err != nil {
		t.Fatalf("trust: %v", err)
	}
	rec, ok := aPeers.Get(bID.ID)
	if !ok {
		t.Fatal("A 侧应已写入 B")
	}
	if rec.PairPort != bSrv.Port() {
		t.Fatalf("A 侧记录的 B 配对端口应为 %d，实际 %d", bSrv.Port(), rec.PairPort)
	}
	bRec, ok := bPeers.Get(aID.ID)
	if !ok {
		t.Fatal("B 侧应已写入 A")
	}
	if bRec.PairPort != aPairPort {
		t.Fatalf("B 侧记录的 A 配对端口应为 %d，实际 %d", aPairPort, bRec.PairPort)
	}

	// 发现层给不出配对端口（mDNS 收不到应答的现场），只靠 peers.json 的记录探。
	live := NewLiveness(aID, aPeers, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	})
	live.Probe(context.Background())
	if !live.Alive(bID.ID) {
		t.Fatal("TOFU 记录带 pairPort 后，liveness 应能探到对端在线")
	}
}

// 旧 peers.json（没记 pairPort）+ mDNS 收不到应答（发现层为空）：三处来源全空时
// 按候选端口试一次，命中 DefaultPairingPort 上的对端，记进 alive 并把应答里的
// pairsPort 当作学到的真实配对端口；下一轮起只用学到的端口，不再试候选。
//
// 会红的改法：
//   - target 去掉候选分支（回到 ok=false）→ calls 停在 0、Alive 为 false；
//   - 只试 peers.json 的 addr 端口、不追加 DefaultPairingPort → 第二轮候选打不中；
//   - probeOne 命中后不写 liveEntry.pairPort → 第三轮仍走候选、拨到 47531/47532。
func TestLivenessLegacyPeerCandidateDefaultPairingPortHits(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	}, func(p *Peer) { p.PairPort = 0 })
	rec, ok := f.live.peers.Get(f.peerID)
	if !ok {
		t.Fatal("fixture 少了配对记录")
	}
	key, err := rec.Key()
	if err != nil {
		t.Fatalf("读记录公钥：%v", err)
	}
	pub := encodePub(key)
	const learnedPort = 52888
	var dialed []string
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		dialed = append(dialed, addr)
		_, p, perr := net.SplitHostPort(addr)
		if perr == nil && (p == strconv.Itoa(DefaultPairingPort) || p == strconv.Itoa(learnedPort)) {
			return IdentifyResult{ID: wantID, PubKey: pub, PairPort: learnedPort}, nil
		}
		return IdentifyResult{}, errors.New("connection refused")
	}
	f.live.Probe(context.Background())
	if !f.live.Alive(f.peerID) {
		t.Fatal("候选端口命中且公钥一致时应判为在线")
	}
	want := []string{
		net.JoinHostPort("127.0.0.1", strconv.Itoa(DefaultPort)),
		net.JoinHostPort("127.0.0.1", strconv.Itoa(DefaultPairingPort)),
	}
	if len(dialed) != len(want) || dialed[0] != want[0] || dialed[1] != want[1] {
		t.Fatalf("应先试 peers.json 的 addr 端口、再试 DefaultPairingPort，实际 %v", dialed)
	}
	f.live.mu.Lock()
	gotPort := f.live.alive[f.peerID].pairPort
	f.live.mu.Unlock()
	if gotPort != learnedPort {
		t.Fatalf("命中后应把应答的 pairPort %d 记为学到的端口，实际 %d", learnedPort, gotPort)
	}
	// 下一轮（TTL 过后）只用学到的端口，不再试候选。
	f.offset.Add(61)
	dialed = dialed[:0]
	f.live.Probe(context.Background())
	if !f.live.Alive(f.peerID) {
		t.Fatal("用学到的端口重探应仍在线")
	}
	if len(dialed) != 1 || dialed[0] != net.JoinHostPort("127.0.0.1", strconv.Itoa(learnedPort)) {
		t.Fatalf("下一轮应只探学到的端口 %d，实际 %v", learnedPort, dialed)
	}
}

// 旧 peers.json 无 pairPort、发现层为空，对端实际在随机端口（非候选）：
// 只试候选端口、不记在线、不 panic、不误报（也不能把对端标成冒充）。
func TestLivenessLegacyPeerCandidateMissStaysOffline(t *testing.T) {
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	}, func(p *Peer) { p.PairPort = 0 })
	realAddr := net.JoinHostPort("127.0.0.1", strconv.Itoa(f.peerSrv.Port()))
	var dialed []string
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		dialed = append(dialed, addr)
		return IdentifyResult{}, errors.New("connection refused")
	}
	f.live.Probe(context.Background())
	if len(dialed) != 2 {
		t.Fatalf("只应试 2 个候选端口，实际 dial %d 次：%v", len(dialed), dialed)
	}
	for _, a := range dialed {
		if a == realAddr {
			t.Fatalf("不该猜中对端实际端口 %s（候选只有 addr 端口与 DefaultPairingPort）", realAddr)
		}
	}
	if f.live.Alive(f.peerID) {
		t.Fatal("候选都不通时不应判为在线")
	}
	if got := len(f.live.alive); got != 0 {
		t.Fatalf("候选都不通不应留下可达记录，实际 %d 条", got)
	}
	rec, ok := f.live.peers.Get(f.peerID)
	if !ok {
		t.Fatal("探测失败不应从 peers 删除记录")
	}
	if rec.ID != f.peerID {
		t.Fatalf("探测失败不应改动配对记录，实际 id=%s", rec.ID)
	}
}

// 候选端口上有应答但公钥与配对记录不符：不算可达（公钥锚是唯一准入）。
func TestLivenessLegacyCandidateImpostorRejected(t *testing.T) {
	other, err := LoadOrCreateIdentity(filepath.Join(t.TempDir(), "impostor"))
	if err != nil {
		t.Fatalf("冒充者身份：%v", err)
	}
	impostorPub := encodePub(other.PublicKey)
	f := newLivenessFixture(t, LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return 0 },
	}, func(p *Peer) { p.PairPort = 0 })
	var calls atomic.Int32
	f.live.identify = func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
		calls.Add(1)
		return IdentifyResult{ID: wantID, PubKey: impostorPub, PairPort: 52888}, nil
	}
	f.live.Probe(context.Background())
	if f.live.Alive(f.peerID) {
		t.Fatal("公钥与配对记录不符的应答不算可达")
	}
	if got := len(f.live.alive); got != 0 {
		t.Fatalf("冒名应答不应留下可达记录，实际 %d 条", got)
	}
	if got := calls.Load(); got != 2 {
		t.Fatalf("两个候选都应试过并各自被公钥锚否掉，实际 dial %d 次", got)
	}
}
