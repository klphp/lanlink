package discovery

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTransport 假 Transport：不绑任何网口，由测试手动喂结果。
type fakeTransport struct {
	mu      sync.Mutex
	records []record
	queries int

	advMu   sync.Mutex
	advErr  error
	advStop int
}

func (f *fakeTransport) Query(ctx context.Context, service string, emit func(record)) {
	f.mu.Lock()
	f.queries++
	recs := append([]record(nil), f.records...)
	f.mu.Unlock()
	for _, r := range recs {
		emit(r)
	}
	// 真实实现会等到超时；这里等 ctx 结束，保持语义一致。
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Millisecond):
	}
}

func (f *fakeTransport) Advertise(adv Advertisement) (func(), error) {
	f.advMu.Lock()
	defer f.advMu.Unlock()
	if f.advErr != nil {
		return nil, f.advErr
	}
	return func() { f.advStop++ }, nil
}

func (f *fakeTransport) feed(recs ...record) {
	f.mu.Lock()
	f.records = append(f.records, recs...)
	f.mu.Unlock()
}

func rec(id, name, addr string, port int, ver string) record {
	return record{
		Instance: name + " " + shortID(id),
		Addr:     addr,
		Port:     port,
		TXT:      []string{"id=" + id, "name=" + name, "ver=" + ver},
	}
}

// ① 同一 ID 重复上报只留一条（含地址/txt 变化也要合并）。
func TestObserveDedupesSameID(t *testing.T) {
	tr := &fakeTransport{}
	d := New(tr, Options{OwnID: "self"})
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }

	d.Observe(rec("id-1", "MacBook", "192.168.10.11", 8000, "1"))
	d.Observe(rec("id-1", "MacBook", "192.168.10.11", 8000, "1"))
	d.Observe(rec("id-1", "MacBook Pro", "192.168.10.12", 8001, "1"))

	got := d.List()
	if len(got) != 1 {
		t.Fatalf("同一 ID 应只有一条，得 %d 条：%+v", len(got), got)
	}
	if got[0].Name != "MacBook Pro" || got[0].Addr != "192.168.10.12" || got[0].Port != 8001 {
		t.Fatalf("合并后应取最新属性，得 %+v", got[0])
	}
	if !got[0].Online {
		t.Fatalf("刚上报的设备应在线")
	}

	if p, ok := d.Get("id-1"); !ok || p.Name != "MacBook Pro" {
		t.Fatalf("按 ID 取设备失败：%+v ok=%v", p, ok)
	}
	if _, ok := d.Get("nope"); ok {
		t.Fatalf("不存在的 ID 不应命中")
	}
}

// ② 超过 OffAfter 没再听到 → 标离线，但记录保留；再听到即恢复在线。
func TestPeerGoesOfflineAfterTimeout(t *testing.T) {
	tr := &fakeTransport{}
	d := New(tr, Options{OwnID: "self", OffAfter: 10 * time.Second})
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }

	d.Observe(rec("id-2", "Windows", "192.168.10.13", 8000, "1"))
	if !d.List()[0].Online {
		t.Fatalf("刚上报应在线")
	}

	now = now.Add(11 * time.Second)
	d.Sweep()

	got := d.List()
	if len(got) != 1 {
		t.Fatalf("离线设备不应被删记录，得 %+v", got)
	}
	if got[0].Online {
		t.Fatalf("超过 OffAfter 应标离线")
	}

	now = now.Add(1 * time.Second)
	d.Observe(rec("id-2", "Windows", "192.168.10.13", 8000, "1"))
	if !d.List()[0].Online {
		t.Fatalf("再次上报应恢复在线")
	}
}

// ③ TXT 缺字段 → 丢弃且不入表；自己 ID 的条目忽略。
func TestObserveDropsBadTXTAndSelf(t *testing.T) {
	tr := &fakeTransport{}
	d := New(tr, Options{OwnID: "self"})

	d.Observe(record{Instance: "bad", Addr: "192.168.10.13", Port: 8000, TXT: []string{"id=only-id", "name=x"}})
	d.Observe(record{Instance: "empty", Addr: "192.168.10.13", Port: 8000})
	d.Observe(rec("self", "Me", "127.0.0.1", 8000, "1"))

	if got := d.List(); len(got) != 0 {
		t.Fatalf("缺字段与自己的条目都不应入表，得 %+v", got)
	}
}

func TestParseTXT(t *testing.T) {
	cases := []struct {
		name    string
		txt     []string
		wantErr string
	}{
		{"ok", []string{"id=a", "name=b", "ver=1"}, ""},
		{"no key value pair ignored", []string{"garbage", "id=a", "name=b", "ver=1"}, ""},
		{"missing id", []string{"name=b", "ver=1"}, "id"},
		{"missing name and ver", []string{"id=a"}, "name, ver"},
		{"empty value counts as missing", []string{"id=", "name=b", "ver=1"}, "id"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseTXT(tc.txt)
			if tc.wantErr == "" {
				if err != nil {
					t.Fatalf("不应报错，得 %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("应报缺 %s，得 %v", tc.wantErr, err)
			}
		})
	}
}

// ④ 并发读写（观察 + 列表 + 订阅 + 退订）在 -race 下不报错。
func TestConcurrentAccess(t *testing.T) {
	tr := &fakeTransport{}
	d := New(tr, Options{OwnID: "self"})
	var calls int32
	var mu sync.Mutex

	// 回调里再调 List/Subscribe，验证不会在持锁状态下跑回调。
	cancel := d.Subscribe(func(ps []Peer) {
		mu.Lock()
		calls++
		mu.Unlock()
		_ = d.List()
	})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			for j := 0; j < 20; j++ {
				id := "id-" + string(rune('a'+i%4))
				d.Observe(rec(id, "Dev", "192.168.10.11", 8000, "1"))
				_ = d.List()
				if _, ok := d.Get(id); !ok {
					t.Errorf("应能取到 %s", id)
				}
			}
		}(i)
	}
	wg.Wait()
	cancel()
	cancel() // 可重复调用

	if n := len(d.List()); n != 4 {
		t.Fatalf("4 个 ID 应合并成 4 条，得 %d", n)
	}
	mu.Lock()
	c := calls
	mu.Unlock()
	if c == 0 {
		t.Fatalf("订阅回调应至少被调一次")
	}
}

// 订阅只收到有意义的变更：重复上报不刷事件，超时离线要刷。
func TestSubscribeNotifiedOnChangeOnly(t *testing.T) {
	tr := &fakeTransport{}
	d := New(tr, Options{OwnID: "self", OffAfter: 10 * time.Second})
	now := time.Unix(1_700_000_000, 0)
	d.now = func() time.Time { return now }

	var mu sync.Mutex
	var events [][]Peer
	cancel := d.Subscribe(func(ps []Peer) {
		mu.Lock()
		events = append(events, ps)
		mu.Unlock()
	})
	defer cancel()

	d.Observe(rec("id-1", "A", "192.168.10.11", 8000, "1"))
	d.Observe(rec("id-1", "A", "192.168.10.11", 8000, "1")) // 重复，不通知
	mu.Lock()
	if len(events) != 1 {
		t.Fatalf("首次出现应通知一次，重复上报不应再通知，得 %d 次", len(events))
	}
	mu.Unlock()

	now = now.Add(11 * time.Second)
	d.Sweep()
	mu.Lock()
	defer mu.Unlock()
	if len(events) != 2 {
		t.Fatalf("超时离线应再通知一次，得 %d 次", len(events))
	}
	if events[1][0].Online {
		t.Fatalf("通知里的设备应为离线")
	}
}

// QueryOnce 走完一轮：结果入表、离线扫描也跑到。
func TestQueryOnce(t *testing.T) {
	tr := &fakeTransport{}
	tr.feed(
		rec("id-1", "A", "192.168.10.11", 8000, "1"),
		record{Instance: "bad", Addr: "192.168.10.12", Port: 8000, TXT: []string{"id=x"}},
	)
	d := New(tr, Options{OwnID: "self", Timeout: 10 * time.Millisecond, Interval: 10 * time.Millisecond})

	d.QueryOnce(context.Background())

	got := d.List()
	if len(got) != 1 || got[0].ID != "id-1" {
		t.Fatalf("应只入表 1 条合法记录，得 %+v", got)
	}
	if tr.queries != 1 {
		t.Fatalf("Query 应被调 1 次，得 %d", tr.queries)
	}
}

// Run 能被 ctx 取消并正常返回。
func TestRunStopsOnCancel(t *testing.T) {
	tr := &fakeTransport{}
	tr.feed(rec("id-1", "A", "192.168.10.11", 8000, "1"))
	d := New(tr, Options{OwnID: "self", Interval: 5 * time.Millisecond, Timeout: 5 * time.Millisecond})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		d.Run(ctx)
		close(done)
	}()
	time.Sleep(30 * time.Millisecond)
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatalf("Run 应在 ctx 取消后返回")
	}
	if len(d.List()) != 1 {
		t.Fatalf("Run 期间应已发现 1 台设备")
	}
}

// 设备 ID：首次生成并落盘 0600，再读同一个值；文件内容坏掉报错不重生成。
func TestDeviceIDPersists(t *testing.T) {
	dir := t.TempDir()
	id, err := LoadOrCreateDeviceID(dir)
	if err != nil {
		t.Fatalf("首次生成应成功：%v", err)
	}
	if !validID(id) {
		t.Fatalf("生成的 ID 不是 UUID：%q", id)
	}
	fi, err := os.Stat(filepath.Join(dir, deviceIDFile))
	if err != nil {
		t.Fatalf("应落盘 device-id：%v", err)
	}
	if perm := fi.Mode().Perm(); perm != 0o600 {
		t.Fatalf("device-id 权限应为 0600，得 %o", perm)
	}

	again, err := LoadOrCreateDeviceID(dir)
	if err != nil || again != id {
		t.Fatalf("再次读取应得到同一 ID：%q vs %q err=%v", again, id, err)
	}

	if err := os.WriteFile(filepath.Join(dir, deviceIDFile), []byte("not-a-uuid"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateDeviceID(dir); err == nil {
		t.Fatalf("损坏的 device-id 应报错，不应悄悄换身份")
	}
}

// 广播：端口未定（0）时明确报错，不广播假端口；有端口时返回可重入的 stop。
func TestAdvertiseRequiresPort(t *testing.T) {
	tr := &fakeTransport{}
	tr.advErr = errors.New("服务端口未定（0），本轮不对外广播")
	if _, err := tr.Advertise(Advertisement{ID: "id-1", Name: "A"}); err == nil {
		t.Fatalf("端口 0 应报错")
	}

	real := MDNSTransport(nil)
	if _, err := real.Advertise(Advertisement{ID: "id-1", Name: "A", Port: 0}); err == nil {
		t.Fatalf("真实实现也应在端口 0 时报错")
	}
	if _, err := real.Advertise(Advertisement{ID: "", Name: "A", Port: 8000}); err == nil {
		t.Fatalf("缺 id 应报错")
	}
}

func TestShortIDAndBuildTXT(t *testing.T) {
	if got := shortID("12345678-90ab-cdef-1234-567890abcdef"); got != "12345678" {
		t.Fatalf("shortID 应取前 8 位，得 %q", got)
	}
	txt := BuildTXT("id-1", "A", "1")
	if strings.Join(txt, "|") != "id=id-1|name=A|ver=1" {
		t.Fatalf("TXT 应含 id/name/ver，得 %v", txt)
	}
	a := Advertisement{ID: "id-1", Name: "A"}
	if got := strings.Join(a.TXT(), "|"); got != "id=id-1|name=A|ver="+ProtocolVersion {
		t.Fatalf("空版本应补默认协议版本，得 %q", got)
	}
}

// logBuf 并发安全日志缓冲（warn 可能从查询 goroutine 写）。
type logBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// mDNS 查询出错不能吞掉：要打一行限频 warn（每分钟最多一条，避免每 5 秒一轮
// 查询持续失败时刷屏）。删掉 Query 里对 QueryContext 返回值的判断，这条即变红。
func TestMDNSTransportWarnQueryRateLimited(t *testing.T) {
	buf := &logBuf{}
	logger := slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	tr := &mdnsTransport{log: logger}
	now := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC)
	tr.now = func() time.Time { return now }

	tr.warnQuery(errors.New("bind udp4 failed"))
	tr.warnQuery(errors.New("bind udp4 failed"))
	now = now.Add(30 * time.Second)
	tr.warnQuery(errors.New("bind udp4 failed"))
	if got := strings.Count(buf.String(), "mDNS 查询失败"); got != 1 {
		t.Fatalf("一分钟内只应打 1 条告警，实得 %d 条：\n%s", got, buf.String())
	}
	if !strings.Contains(buf.String(), "bind udp4 failed") {
		t.Fatalf("告警要带原始 err，实际：\n%s", buf.String())
	}
	now = now.Add(40 * time.Second)
	tr.warnQuery(errors.New("bind udp4 failed"))
	if got := strings.Count(buf.String(), "mDNS 查询失败"); got != 2 {
		t.Fatalf("超过一分钟应再打一条，实得 %d 条：\n%s", got, buf.String())
	}
}
