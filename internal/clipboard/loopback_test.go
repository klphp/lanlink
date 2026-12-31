package clipboard

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// loopbackNode 一个回环节点：独立配置目录、独立身份、独立监听端口。
type loopbackNode struct {
	dir    string
	name   string
	ident  *pair.Identity
	peers  *pair.Peers
	store  *Store
	syncer *Syncer
	srv    *pair.Server
	addr   string
}

func newLoopbackNode(t *testing.T, name string) *loopbackNode {
	t.Helper()
	dir := t.TempDir()
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("创建身份失败：%v", err)
	}
	ps, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("打开配对记录失败：%v", err)
	}
	st, err := New(dir, DefaultLimit)
	if err != nil {
		t.Fatalf("打开剪贴板历史失败：%v", err)
	}
	syncer := NewSyncer(st, ident, ps, nil)
	// Port:-1 = 让系统分配端口（仅测试用）。
	srv, err := pair.NewServer(ident, ps, pair.ServerOptions{Port: -1})
	if err != nil {
		t.Fatalf("起服务端失败：%v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	syncer.Register(srv)
	return &loopbackNode{
		dir: dir, name: name, ident: ident, peers: ps, store: st, syncer: syncer,
		srv: srv, addr: "127.0.0.1:" + strconv.Itoa(srv.Port()),
	}
}

func (n *loopbackNode) peerFor(other *loopbackNode) pair.Peer {
	return pair.Peer{
		ID:     other.ident.ID,
		Name:   other.name,
		PubKey: base64.StdEncoding.EncodeToString(other.ident.PublicKey),
		Addr:   other.addr,
	}
}

// TestLoopbackSync 真实回环：两台节点互相配对后，A 的新增条目能经可信通道进到 B。
// 未配对的方向（B 没配 A 的公钥）调用被拒，B 的历史不受影响。
func TestLoopbackSync(t *testing.T) {
	a := newLoopbackNode(t, "A")
	b := newLoopbackNode(t, "B")

	// 先不配对直接推：应被拒（对端不认这把公钥）。
	e0, _, err := a.store.Add(KindText, []byte("before-pair"), "A")
	if err != nil {
		t.Fatal(err)
	}
	resp, err := pair.Call(context.Background(), b.addr, a.ident, a.peerFor(b), pair.Request{
		Op:   OpPush,
		Body: mustJSON(t, pushPayload{Entry: e0}),
	})
	if err == nil && resp.OK {
		t.Fatalf("未配对时推送应被拒绝，却成功了：%+v", resp)
	}
	if _, ok := b.store.Get(e0.ID); ok {
		t.Fatalf("未配对不允许写入对端历史")
	}

	// 互相配对：A 记 B，B 记 A。
	if err := a.peers.Add(a.peerFor(b)); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerFor(a)); err != nil {
		t.Fatal(err)
	}

	e1, _, err := a.store.Add(KindText, []byte("hello-loopback"), "A")
	if err != nil {
		t.Fatal(err)
	}
	a.syncer.Publish(context.Background(), e1)

	deadline := time.Now().Add(3 * time.Second)
	for {
		if got, ok := b.store.Get(e1.ID); ok {
			if got.Text != "hello-loopback" || got.SourceDevice != "A" || got.Hash != e1.Hash {
				t.Fatalf("对端条目内容不对：%+v", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到 A 的条目经通道同步到 B")
		}
		time.Sleep(20 * time.Millisecond)
	}

	// 锁定状态变化同步到对端。
	if err := a.store.SetLocked(e1.ID, true); err != nil {
		t.Fatal(err)
	}
	a.syncer.PublishLock(context.Background(), e1.ID, true)
	deadline = time.Now().Add(3 * time.Second)
	for {
		if got, ok := b.store.Get(e1.ID); ok && got.Locked {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到锁定状态同步到 B")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// TestLoopbackDenyRejects 对端操作权限=禁止时，远端推来的条目被拒收且对端历史不改。
func TestLoopbackDenyRejects(t *testing.T) {
	a := newLoopbackNode(t, "A")
	b := newLoopbackNode(t, "B")
	if err := a.peers.Add(a.peerFor(b)); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerFor(a)); err != nil {
		t.Fatal(err)
	}
	b.store.SetOpPermission(func() string { return "deny" })

	e, _, err := a.store.Add(KindText, []byte("blocked"), "A")
	if err != nil {
		t.Fatal(err)
	}
	a.syncer.Publish(context.Background(), e)

	time.Sleep(300 * time.Millisecond)
	if _, ok := b.store.Get(e.ID); ok {
		t.Fatalf("操作权限=禁止时不该收下远端条目")
	}
	// 直接调用应得到明确的 permissionDenied 错误，不是静默超时。
	_, err = pair.Call(context.Background(), b.addr, a.ident, a.peerFor(b), pair.Request{
		Op:   OpPush,
		Body: mustJSON(t, pushPayload{Entry: e}),
	})
	if err == nil {
		t.Fatalf("禁止状态下应返回错误")
	}
	if !errors.Is(err, ErrDenied) && !containsStr(err.Error(), "permissionDenied") {
		t.Fatalf("错误应点名 permissionDenied，得：%v", err)
	}
}

func mustJSON(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("序列化失败：%v", err)
	}
	return b
}

func containsStr(s, sub string) bool { return strings.Contains(s, sub) }

// TestLoopbackLargeImageSync 大于旧 64KB 上限的图片条目（>100KB base64 后约 140KB）
// 经可信通道同步到对端，两端条数一致、内容一致。
func TestLoopbackLargeImageSync(t *testing.T) {
	a := newLoopbackNode(t, "A")
	b := newLoopbackNode(t, "B")
	if err := a.peers.Add(a.peerFor(b)); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerFor(a)); err != nil {
		t.Fatal(err)
	}
	// 120KB 图片：base64 后约 160KB，旧上限 64KB 必被截断。
	img := make([]byte, 120*1024)
	for i := range img {
		img[i] = byte(i * 7 % 251)
	}
	e, added, err := a.store.Add(KindImage, img, "A")
	if err != nil || !added {
		t.Fatalf("本机新增图片失败：added=%v err=%v", added, err)
	}
	if e.Size != len(img) {
		t.Fatalf("条目 size 不对：%d != %d", e.Size, len(img))
	}
	a.syncer.Publish(context.Background(), e)

	deadline := time.Now().Add(8 * time.Second)
	for {
		got, ok := b.store.Get(e.ID)
		if ok {
			if got.Hash != e.Hash || got.Size != e.Size || len(got.Data) != len(img) {
				t.Fatalf("对端图片条目不对：hash=%s size=%d data=%d", got.Hash, got.Size, len(got.Data))
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("等不到大图片条目同步到 B（B 条数 %d）", countOf(b.store))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if at, bt := countOf(a.store), countOf(b.store); at != bt || at != 1 {
		t.Fatalf("两端条数应一致且为 1，得 A=%d B=%d", at, bt)
	}
	_ = base64.StdEncoding // 保留导入给 peerFor 的 base64 用
}

func countOf(s *Store) int {
	n, _ := s.Count()
	return n
}

// TestLoopbackReconcileByHash 推送阶段对端不在（离线），恢复后按 hash 对账把缺的条目补齐，
// 已有的 hash 不重复推（幂等）。
func TestLoopbackReconcileByHash(t *testing.T) {
	a := newLoopbackNode(t, "A")
	b := newLoopbackNode(t, "B")
	if err := a.peers.Add(a.peerFor(b)); err != nil {
		t.Fatal(err)
	}
	if err := b.peers.Add(b.peerFor(a)); err != nil {
		t.Fatal(err)
	}
	// B 已有的条目（hash 应在对账时被判为已有，不重复推）。
	shared, _, err := a.store.Add(KindText, []byte("already-there"), "A")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.store.Add(KindText, []byte("already-there"), "B"); err != nil {
		t.Fatal(err)
	}
	missed, _, err := a.store.Add(KindText, []byte("missed-while-offline"), "A")
	if err != nil {
		t.Fatal(err)
	}
	a.syncer.markDirty(b.ident.ID)
	a.syncer.reconcile(context.Background())

	deadline := time.Now().Add(3 * time.Second)
	for {
		if got, ok := b.store.Get(missed.ID); ok {
			if got.Text != "missed-while-offline" {
				t.Fatalf("补齐的条目内容不对：%+v", got)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("对账没把缺的条目补到 B（B 条数 %d）", countOf(b.store))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if at, bt := countOf(a.store), countOf(b.store); at != bt || at != 2 {
		t.Fatalf("对账后两端条数应一致且为 2（已有 hash 不重复加），得 A=%d B=%d", at, bt)
	}
	// 再跑一次对账：幂等，条数不变。
	a.syncer.markDirty(b.ident.ID)
	a.syncer.reconcile(context.Background())
	if at, bt := countOf(a.store), countOf(b.store); at != 2 || bt != 2 {
		t.Fatalf("重复对账应幂等，得 A=%d B=%d", at, bt)
	}
	_ = shared
}
