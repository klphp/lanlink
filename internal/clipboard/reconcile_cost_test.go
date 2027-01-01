package clipboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// stubPusher 可编程的 Pusher 桩：digest 回固定 hash 列表，push 按 err 返回。
type stubPusher struct {
	mu          sync.Mutex
	have        []string
	digestCalls int
	pushCalls   int
	pushBytes   int
	pushErr     error
}

func (p *stubPusher) Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch req.Op {
	case OpDigest:
		p.digestCalls++
		body, _ := json.Marshal(digestPayload{Hashes: p.have})
		return pair.Response{OK: true, Body: body}, nil
	case OpPush:
		p.pushCalls++
		p.pushBytes += len(req.Body)
		if p.pushErr != nil {
			return pair.Response{}, p.pushErr
		}
		return pair.Response{OK: true}, nil
	}
	return pair.Response{}, errors.New("unexpected op")
}

func (p *stubPusher) snapshot() (digest, push, bytes int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.digestCalls, p.pushCalls, p.pushBytes
}

// countMarshal 把 marshalPushPayload 换成计数器，返回计数指针与还原函数。
func countMarshal(t *testing.T) *int {
	t.Helper()
	orig := marshalPushPayload
	n := 0
	marshalPushPayload = func(e Entry) ([]byte, error) {
		n++
		return orig(e)
	}
	t.Cleanup(func() { marshalPushPayload = orig })
	return &n
}

func newTestSyncer(t *testing.T, s *Store) (*Syncer, *bytes.Buffer) {
	t.Helper()
	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return NewSyncer(s, nil, nil, log), buf
}

func allHashes(s *Store) []string {
	ms := s.meta()
	out := make([]string, 0, len(ms))
	for i := len(ms) - 1; i >= 0; i-- {
		out = append(out, ms[i].Hash)
	}
	return out
}

// TestReconcileDoesNotRemarshalKnownHashes 对端已有的 hash 必须在对 ser 化之前就跳过：
// 全表都在对端时一次都不 marshal；只缺一条时恰好 marshal 一条。
func TestReconcileDoesNotRemarshalKnownHashes(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	for _, txt := range []string{"a", "b", "c", "d"} {
		if _, _, err := s.Add(KindText, []byte(txt), "me"); err != nil {
			t.Fatal(err)
		}
	}
	syn, _ := newTestSyncer(t, s)
	peer := pair.Peer{ID: "p1", Name: "P1"}

	counter := countMarshal(t)
	p := &stubPusher{have: allHashes(s)}
	syn.reconcilePeer(context.Background(), p, peer)
	if *counter != 0 {
		t.Fatalf("对端已有全部 hash 时不应序列化任何条目，实际 marshal %d 次", *counter)
	}
	if _, push, _ := p.snapshot(); push != 0 {
		t.Fatalf("不应有 push，得 %d", push)
	}

	// 对端缺一条（"a"）：只序列化缺的那条，不重序列化已有的三条。
	p.have = nil
	for _, h := range allHashes(s) {
		if h != HashContent([]byte("a")) {
			p.have = append(p.have, h)
		}
	}
	*counter = 0
	syn.reconcilePeer(context.Background(), p, peer)
	if *counter != 1 {
		t.Fatalf("只缺一条时应恰好序列化 1 条，实际 %d 次", *counter)
	}
	if _, push, _ := p.snapshot(); push != 1 {
		t.Fatalf("应推 1 条，得 %d", push)
	}
}

// TestReconcileOversizeWarnsOnce 超过对账推送上限的条目跳过且只 warn 一次，
// 后续对账轮次不再重复 warn、也不再重推它。
func TestReconcileOversizeWarnsOnce(t *testing.T) {
	orig := maxPushEntryBytes
	maxPushEntryBytes = 1 << 10
	t.Cleanup(func() { maxPushEntryBytes = orig })

	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	big := bytes.Repeat([]byte("x"), 4096)
	if _, _, err := s.Add(KindImage, big, "me"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(KindText, []byte("small"), "me"); err != nil {
		t.Fatal(err)
	}
	syn, buf := newTestSyncer(t, s)
	peer := pair.Peer{ID: "p1", Name: "P1"}
	p := &stubPusher{have: []string{HashContent([]byte("small"))}}

	for i := 0; i < 3; i++ {
		syn.reconcilePeer(context.Background(), p, peer)
	}
	if got := strings.Count(buf.String(), "超过对账推送上限"); got != 1 {
		t.Fatalf("超大条目应只 warn 一次，实际 %d 次\n%s", got, buf.String())
	}
	if _, push, _ := p.snapshot(); push != 0 {
		t.Fatalf("超大条目不应被推，实际 push %d 次", push)
	}
}

// TestReconcileBackoffOnFailure 对账失败后进入退避：下一轮不再打 digest，
// 退避时间到了才再试一次；成功后退避清空。
func TestReconcileBackoffOnFailure(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Add(KindText, []byte("hello"), "me"); err != nil {
		t.Fatal(err)
	}
	syn, _ := newTestSyncer(t, s)
	now := time.Unix(1700000000, 0)
	syn.now = func() time.Time { return now }
	peer := pair.Peer{ID: "p1", Name: "P1"}

	// digest 失败（pushErr 只影响 push；先用一个始终失败的桩）
	p := &stubPusher{pushErr: errors.New("boom")}
	syn.reconcilePeer(context.Background(), p, peer)
	if d, _, _ := p.snapshot(); d != 1 {
		t.Fatalf("首轮应打 1 次 digest，得 %d", d)
	}
	// 退避期内：不再打 digest
	syn.reconcilePeer(context.Background(), p, peer)
	if d, _, _ := p.snapshot(); d != 1 {
		t.Fatalf("退避期内不应再打 digest，得 %d", d)
	}
	// 时间推进过第一档退避（15s）：再试一次；这轮 push 仍失败 → 退避翻倍到 30s
	now = now.Add(reconcileInterval + time.Second)
	syn.reconcilePeer(context.Background(), p, peer)
	if d, _, _ := p.snapshot(); d != 2 {
		t.Fatalf("退避到期后应再打 1 次 digest，得 %d", d)
	}
	// 退避翻倍后 15s 内不该重试
	now = now.Add(reconcileInterval + time.Second)
	syn.reconcilePeer(context.Background(), p, peer)
	if d, _, _ := p.snapshot(); d != 2 {
		t.Fatalf("退避翻倍后 15s 内不应重试，得 %d 次 digest", d)
	}
	// 成功一次后退避清空（先推到超上限，跨过 30s 退避）
	now = now.Add(reconcileBackoffMax)
	p.pushErr = nil
	p.have = allHashes(s)
	syn.reconcilePeer(context.Background(), p, peer)
	if d, _, _ := p.snapshot(); d != 3 {
		t.Fatalf("退避上限到后应重试，得 %d", d)
	}
	if _, ok := syn.backoffWait(peer.ID); ok {
		t.Fatalf("成功后应清掉退避")
	}
}

// TestReconcileBudgetDefersRest 预算用完时余下的条目留到下一轮（保持 dirty），
// 且一轮里不会把剩余条目全序列化一遍。
func TestReconcileBudgetDefersRest(t *testing.T) {
	orig := reconcilePushBudget
	reconcilePushBudget = 200 // 只够推一条 150B 的条目
	t.Cleanup(func() { reconcilePushBudget = orig })

	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		if _, _, err := s.Add(KindText, bytes.Repeat([]byte{byte('a' + i)}, 150), "me"); err != nil {
			t.Fatal(err)
		}
	}
	syn, _ := newTestSyncer(t, s)
	peer := pair.Peer{ID: "p1", Name: "P1"}
	counter := countMarshal(t)
	p := &stubPusher{}

	syn.reconcilePeer(context.Background(), p, peer)
	_, push, _ := p.snapshot()
	if push != 1 {
		t.Fatalf("预算 200 只够推 1 条 150B，实际 push %d", push)
	}
	if *counter > 2 {
		t.Fatalf("预算用完后不应继续序列化余下条目，实际 marshal %d 次", *counter)
	}
	syn.mu.Lock()
	dirty := syn.dirty[peer.ID]
	syn.mu.Unlock()
	if !dirty {
		t.Fatalf("有未推完的条目时应保持 dirty，下一轮再补")
	}
}
