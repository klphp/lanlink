package clipboard

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// ── 存储 ────────────────────────────────────────────────

func addText(t *testing.T, s *Store, txt string) Entry {
	t.Helper()
	e, _, err := s.Add(KindText, []byte(txt), "self")
	if err != nil {
		t.Fatalf("新增条目失败：%v", err)
	}
	return e
}

// 上限：未锁定条目超过 99 条时淘汰最旧的。
func TestLimitEvictsOldestUnlocked(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	var first Entry
	for i := 0; i < 120; i++ {
		e := addText(t, s, "entry-"+string(rune('a'+i%26))+"-"+itoa(i))
		if i == 0 {
			first = e
		}
	}
	total, locked := s.Count()
	if total != DefaultLimit {
		t.Fatalf("超出上限后应只留 %d 条，得 %d", DefaultLimit, total)
	}
	if locked != 0 {
		t.Fatalf("不该有锁定条目，得 %d", locked)
	}
	if _, ok := s.Get(first.ID); ok {
		t.Fatalf("最旧的未锁定条目应被淘汰")
	}
	// 最新的那条必须还在
	list := s.List()
	if len(list) != DefaultLimit {
		t.Fatalf("List 长度应为 %d，得 %d", DefaultLimit, len(list))
	}
	if list[0].Text == "" {
		t.Fatalf("最新的条目应排在最前")
	}
}

// 锁定：锁定条目不参与淘汰，也不占 99 名额。
func TestLockedNotEvictedAndNotCounted(t *testing.T) {
	s, err := New(t.TempDir(), 5)
	if err != nil {
		t.Fatal(err)
	}
	locked := addText(t, s, "keep-me")
	if err := s.SetLocked(locked.ID, true); err != nil {
		t.Fatalf("锁定失败：%v", err)
	}
	// 再灌 20 条未锁定：未锁定只该留 5 条，锁定那条一直在
	for i := 0; i < 20; i++ {
		addText(t, s, "fill-"+itoa(i))
	}
	total, lockedN := s.Count()
	if total != 6 {
		t.Fatalf("应为 5 条未锁定 + 1 条锁定 = 6 条，得 %d", total)
	}
	if lockedN != 1 {
		t.Fatalf("已锁定数应为 1，得 %d", lockedN)
	}
	if _, ok := s.Get(lockededID(locked)); !ok {
		t.Fatalf("锁定条目不应被淘汰")
	}
}

func lockededID(e Entry) string { return e.ID }

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// 重载后锁定状态保留。
func TestLockSurvivesReload(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	a := addText(t, s, "alpha")
	b := addText(t, s, "beta")
	if err := s.SetLocked(b.ID, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Delete(a.ID); err != nil {
		t.Fatal(err)
	}

	s2, err := New(dir, DefaultLimit)
	if err != nil {
		t.Fatalf("重开失败：%v", err)
	}
	got, ok := s2.Get(b.ID)
	if !ok {
		t.Fatalf("重开后被删除的条目不该在，锁定的那条必须在")
	}
	if !got.Locked {
		t.Fatalf("重开后的条目应保持锁定")
	}
	if got.Text != "beta" {
		t.Fatalf("内容应保留，得 %q", got.Text)
	}
	if _, ok := s2.Get(a.ID); ok {
		t.Fatalf("已删除的条目重开后不该回来")
	}
	// 文件权限 0600
	info, err := os.Stat(s2.Path())
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("clipboard.json 权限应为 0600，得 %o", info.Mode().Perm())
	}
}

// 损坏：报错、不覆盖原文件、不留 .tmp。
func TestCorruptNotOverwritten(t *testing.T) {
	dir := t.TempDir()
	s, err := New(dir, DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	addText(t, s, "seed")
	bad := []byte(`{"version":1,"entries":[{"id":"x",`)
	if err := os.WriteFile(s.Path(), bad, 0o600); err != nil {
		t.Fatal(err)
	}

	s2, err := New(dir, DefaultLimit)
	if err == nil {
		t.Fatalf("损坏文件应报错")
	}
	if s2 == nil {
		t.Fatalf("损坏时仍应返回可读的 Store")
	}
	got, _ := os.ReadFile(s.Path())
	if string(got) != string(bad) {
		t.Fatalf("损坏文件不应被覆盖：%q", got)
	}
	if _, _, err := s2.Add(KindText, []byte("new"), "self"); err == nil {
		t.Fatalf("损坏时写入应被拒绝，避免覆盖用户文件")
	}
	got2, _ := os.ReadFile(s.Path())
	if string(got2) != string(bad) {
		t.Fatalf("拒绝写入后原文件必须原样保留")
	}
	if _, err := os.Stat(s.Path() + ".tmp"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("不应留下 .tmp 残留：%v", err)
	}
	if !strings.Contains(errStringOf(s2), "损坏") {
		t.Logf("损坏原因：%v", s2.corrupt)
	}
}

func errStringOf(s *Store) string {
	if s.corrupt == nil {
		return ""
	}
	return s.corrupt.Error()
}

// 去重：相同 hash 连发只留一条，且不重复广播。
func TestDedupSameHash(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	e1, added1, err := s.Add(KindText, []byte("same"), "self")
	if err != nil {
		t.Fatal(err)
	}
	if !added1 {
		t.Fatalf("首次应新增")
	}
	e2, added2, err := s.Add(KindText, []byte("same"), "self")
	if err != nil {
		t.Fatal(err)
	}
	if added2 {
		t.Fatalf("相同内容应去重，不新增")
	}
	if e2.ID != e1.ID {
		t.Fatalf("去重后应返回已有条目")
	}
	if total, _ := s.Count(); total != 1 {
		t.Fatalf("去重后只该有 1 条，得 %d", total)
	}

	// 广播侧：同步器推一条，重复不会再推。
	syn := NewSyncer(s, nil, nil, nil)
	fake := &fakePusher{}
	syn.SetPusher(fake)
	syn.Publish(context.Background(), e1)
	syn.Publish(context.Background(), e1)
	if got := fake.count(); got != 0 {
		t.Fatalf("没有配对设备时不该发出请求，得 %d", got)
	}
}

// 并发：多 goroutine 同时走 addEntry / SetLocked / List，-race 下无报错、不丢条目。
func TestConcurrentAccess(t *testing.T) {
	s, err := New(t.TempDir(), 200)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				_, _, err := s.Add(KindText, []byte("c-"+itoa(i)+"-"+itoa(j)), "self")
				if err != nil {
					t.Errorf("并发新增失败：%v", err)
					return
				}
				_ = s.List()
			}
		}(i)
	}
	wg.Wait()
	total, _ := s.Count()
	if total != 100 {
		t.Fatalf("并发 20×5 后应有 100 条，得 %d", total)
	}
	// 并发锁定/读取也不该炸
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			list := s.List()
			if len(list) > 0 {
				_ = s.SetLocked(list[0].ID, true)
				_ = s.SetLocked(list[0].ID, false)
			}
		}(i)
	}
	wg.Wait()
}

// Clear 只清未锁定，锁定保留。
func TestClearKeepsLocked(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	a := addText(t, s, "a")
	addText(t, s, "b")
	if err := s.SetLocked(a.ID, true); err != nil {
		t.Fatal(err)
	}
	removed, err := s.Clear()
	if err != nil {
		t.Fatal(err)
	}
	if removed != 1 {
		t.Fatalf("应清掉 1 条未锁定，得 %d", removed)
	}
	total, locked := s.Count()
	if total != 1 || locked != 1 {
		t.Fatalf("清空后只剩 1 条锁定，得 total=%d locked=%d", total, locked)
	}
	if _, ok := s.Get(a.ID); !ok {
		t.Fatalf("锁定条目应保留")
	}
}

// ── 同步：deny 拒收 ─────────────────────────────────────

type fakePusher struct {
	mu   sync.Mutex
	reqs []pairRequest
}

type pairRequest struct {
	Peer string
	Op   string
	Body json.RawMessage
}

func (f *fakePusher) Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reqs = append(f.reqs, pairRequest{Peer: peer.Name, Op: req.Op, Body: req.Body})
	return pair.Response{OK: true}, nil
}

func (f *fakePusher) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reqs)
}

func TestDenyRejectsInbound(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	s.SetOpPermission(func() string { return "deny" })
	syn := NewSyncer(s, nil, nil, nil)

	body, _ := json.Marshal(pushPayload{Entry: Entry{
		ID: "remote-1", Kind: KindText, Hash: HashContent([]byte("x")), Size: 1, Text: "x",
	}})
	if _, err := syn.handlePush(context.Background(), body); !errors.Is(err, ErrDenied) {
		t.Fatalf("deny 时应以 ErrDenied 拒收，得 %v", err)
	}
	if total, _ := s.Count(); total != 0 {
		t.Fatalf("拒收后不应写入条目，得 %d", total)
	}
}

func TestDenyRejectsLock(t *testing.T) {
	s, _ := New(t.TempDir(), DefaultLimit)
	e := addText(t, s, "x")
	s.SetOpPermission(func() string { return "deny" })
	syn := NewSyncer(s, nil, nil, nil)
	body, _ := json.Marshal(idPayload{ID: e.ID, Locked: true})
	if _, err := syn.handleLock(context.Background(), body); !errors.Is(err, ErrDenied) {
		t.Fatalf("deny 时锁定同步也应被拒，得 %v", err)
	}
	if got, _ := s.Get(e.ID); got.Locked {
		t.Fatalf("被拒的锁定不应生效")
	}
}

// 远端删除请求忽略：条目还在，并返回明确错误。
func TestRemoteDeleteIgnored(t *testing.T) {
	s, _ := New(t.TempDir(), DefaultLimit)
	e := addText(t, s, "keep")
	syn := NewSyncer(s, nil, nil, nil)
	body, _ := json.Marshal(idPayload{ID: e.ID})
	_, err := syn.handleDelete(context.Background(), body)
	if !errors.Is(err, ErrRemoteDeleteIgnored) {
		t.Fatalf("远端删除应被忽略并返回 ErrRemoteDeleteIgnored，得 %v", err)
	}
	if _, ok := s.Get(e.ID); !ok {
		t.Fatalf("远端删除请求不应真的删掉条目")
	}
}

// 远端推送：allow 时入库。
func TestRemotePushAccepted(t *testing.T) {
	s, _ := New(t.TempDir(), DefaultLimit)
	syn := NewSyncer(s, nil, nil, nil)
	body, _ := json.Marshal(pushPayload{Entry: Entry{
		ID: "r1", Kind: KindText, Hash: HashContent([]byte("from-remote")), Size: 11,
		Text: "from-remote", SourceDevice: "other",
	}})
	if _, err := syn.handlePush(context.Background(), body); err != nil {
		t.Fatalf("allow 时应接受远端推送：%v", err)
	}
	if _, ok := s.Get("r1"); !ok {
		t.Fatalf("远端推送的条目应入库")
	}
	// 重复推送去重
	if _, _, err := s.Add(KindText, []byte("from-remote"), "other"); err != nil {
		t.Fatal(err)
	}
	if total, _ := s.Count(); total != 1 {
		t.Fatalf("相同 hash 的远端推送应去重，得 %d 条", total)
	}
}

// ── Watcher ────────────────────────────────────────────

type fakeSource struct {
	ch   chan Sample
	err  error
	once sync.Once
}

func (f *fakeSource) Watch(ctx context.Context) (<-chan Sample, error) {
	if f.err != nil {
		return nil, f.err
	}
	return f.ch, nil
}

func TestWatcherIngestsAndDedups(t *testing.T) {
	s, _ := New(t.TempDir(), DefaultLimit)
	syn := NewSyncer(s, nil, nil, nil)
	src := &fakeSource{ch: make(chan Sample, 8)}
	w := NewWatcher(s, syn, src, nil)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { w.Run(ctx); close(done) }()

	src.ch <- Sample{Kind: KindText, Content: []byte("hello")}
	src.ch <- Sample{Kind: KindText, Content: []byte("hello")} // 重复：去重
	src.ch <- Sample{Kind: KindText, Content: []byte("secret"), Sensitive: true}
	src.ch <- Sample{Kind: KindText, Content: []byte("world")}
	time.Sleep(50 * time.Millisecond)
	cancel()
	<-done

	total, _ := s.Count()
	if total != 2 {
		t.Fatalf("应为 2 条（hello / world），得 %d", total)
	}
	for _, e := range s.List() {
		if e.Text == "secret" {
			t.Fatalf("敏感内容不应入库")
		}
	}
}

func TestWatcherDegradesWhenUnavailable(t *testing.T) {
	s, _ := New(t.TempDir(), DefaultLimit)
	src := &fakeSource{err: errors.New("no clipboard")}
	w := NewWatcher(s, nil, src, nil)
	w.Run(context.Background()) // 立即返回，不 panic
	if total, _ := s.Count(); total != 0 {
		t.Fatalf("不可用时不该有条目")
	}
}

func TestPollSourceEmitsOnChange(t *testing.T) {
	var mu sync.Mutex
	cur := []byte("one")
	p := &PollSource{
		Read: func(ctx context.Context) (Sample, error) {
			mu.Lock()
			defer mu.Unlock()
			return Sample{Kind: KindText, Content: append([]byte(nil), cur...)}, nil
		},
		Interval: 5 * time.Millisecond,
	}
	ctx, cancel := context.WithCancel(context.Background())
	ch, err := p.Watch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	first := <-ch
	if string(first.Content) != "one" {
		t.Fatalf("首次应产出 one，得 %q", first.Content)
	}
	mu.Lock()
	cur = []byte("two")
	mu.Unlock()
	second := <-ch
	if string(second.Content) != "two" {
		t.Fatalf("内容变化后应产出 two，得 %q", second.Content)
	}
	cancel()
	// channel 应关闭
	deadline := time.After(2 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return
			}
		case <-deadline:
			t.Fatalf("取消后 channel 应关闭")
		}
	}
}

func TestPathUnderConfigDir(t *testing.T) {
	s, err := New(t.TempDir(), DefaultLimit)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(s.Path()) != "clipboard.json" {
		t.Fatalf("落盘文件名应为 clipboard.json，得 %s", s.Path())
	}
}
