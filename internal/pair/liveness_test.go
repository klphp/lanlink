package pair

import (
	"context"
	"encoding/base64"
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
	o := LivenessOptions{
		Log:        opts.Log,
		TTL:        opts.TTL,
		PairPortOf: func(id string) int { return peerSrv.Port() },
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
