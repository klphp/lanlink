package transfer

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// ── 测试夹具 ────────────────────────────────────────────────────────────────

// node 一个回环节点：独立配置目录、独立身份、独立端口、独立接收目录。
type node struct {
	dir     string
	recvDir string
	ident   *pair.Identity
	peers   *pair.Peers
	rcv     *Receiver
	snd     *Sender
	srv     *pair.Server
	addr    string
}

func newNode(t *testing.T, name string) *node {
	t.Helper()
	dir := t.TempDir()
	recv := filepath.Join(dir, "recv")
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("创建身份失败：%v", err)
	}
	ps, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("打开配对记录失败：%v", err)
	}
	rcv := NewReceiver(ReceiverOptions{Dir: func() string { return recv }})
	srv, err := pair.NewServer(ident, ps, pair.ServerOptions{Port: -1})
	if err != nil {
		t.Fatalf("起服务端失败：%v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("监听失败：%v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rcv.Register(srv)
	snd := NewSender(ident, ps, SenderOptions{Chunk: 16})
	return &node{
		dir: dir, recvDir: recv, ident: ident, peers: ps, rcv: rcv, snd: snd,
		srv: srv, addr: "127.0.0.1:" + strconv.Itoa(srv.Port()),
	}
}

func (n *node) peerFor(other *node) pair.Peer {
	return pair.Peer{
		ID:     other.ident.ID,
		Name:   "peer",
		PubKey: base64.StdEncoding.EncodeToString(other.ident.PublicKey),
		Addr:   other.addr,
	}
}

func (n *node) pairWith(t *testing.T, other *node) {
	t.Helper()
	if err := n.peers.Add(n.peerFor(other)); err != nil {
		t.Fatal(err)
	}
	if err := other.peers.Add(other.peerFor(n)); err != nil {
		t.Fatal(err)
	}
}

func writeFile(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// ── 最小单测：文件名清洗、改名、展开 ~ ──────────────────────────────────────

func TestCleanName(t *testing.T) {
	cases := []struct {
		in      string
		wantErr bool
	}{
		{"a.txt", false},
		{"报告 2024.pdf", false},
		{"", true},
		{"../evil.txt", true},
		{"dir/a.txt", true},
		{`dir\a.txt`, true},
		{"..", true},
		{".", true},
		{"a\x00b", true},
		{strings.Repeat("x", 256), true},
	}
	for _, c := range cases {
		_, err := cleanName(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("cleanName(%q) err=%v, wantErr=%v", c.in, err, c.wantErr)
		}
		if err != nil && !errors.Is(err, ErrBadName) {
			t.Errorf("cleanName(%q) 应返回 ErrBadName，得 %v", c.in, err)
		}
	}
}

func TestUniquePath(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.txt", "a (1).txt", "a (2).txt", "b.tar.gz", "b.tar (1).gz"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cases := []struct{ name, want string }{
		{"a.txt", "a (3).txt"},
		{"b.tar.gz", "b.tar (2).gz"},
		{"new.txt", "new.txt"},
		{"noext", "noext"},
	}
	for _, c := range cases {
		got := filepath.Base(uniquePath(dir, c.name))
		if got != c.want {
			t.Errorf("uniquePath(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestExpandHome(t *testing.T) {
	// 只验证形状，不依赖真实主目录内容。
	got, err := ExpandHome("~/Downloads/LanLink")
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(got) || !strings.HasSuffix(got, filepath.Join("Downloads", "LanLink")) {
		t.Errorf("ExpandHome 结果不对：%q", got)
	}
	if _, err := ExpandHome("   "); err == nil {
		t.Error("空路径应报错")
	}
	if p, err := ExpandHome("/tmp/x"); err != nil || p != "/tmp/x" {
		t.Errorf("绝对路径应原样返回，得 %q %v", p, err)
	}
}

// ── 正常传输：内容一致、状态/字节数正确 ────────────────────────────────────

func TestLoopbackSendFile(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B")
	a.pairWith(t, b)

	payload := bytes.Repeat([]byte("lanlink-transfer-"), 20)
	src := writeFile(t, t.TempDir(), "hello.txt", payload)

	id, err := a.snd.SendFile(context.Background(), a.peerFor(b), src)
	if err != nil {
		t.Fatalf("发送失败：%v", err)
	}
	got, err := os.ReadFile(filepath.Join(b.recvDir, "hello.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("落盘内容与发送内容不一致：%d vs %d 字节", len(got), len(payload))
	}

	// 发送端有状态记录：完成、字节数等于文件大小。
	tr, ok := a.snd.Get(id)
	if !ok {
		t.Fatal("发送端没有这次传输的记录")
	}
	if tr.Status != StatusDone || tr.Bytes != int64(len(payload)) {
		t.Fatalf("发送端记录不对：%+v", tr)
	}
	// 接收端也有记录：完成、同名落盘。
	rr, ok := b.rcv.Get(id)
	if !ok {
		t.Fatal("接收端没有这次传输的记录")
	}
	if rr.Status != StatusDone || rr.Name != "hello.txt" || rr.Bytes != int64(len(payload)) {
		t.Fatalf("接收端记录不对：%+v", rr)
	}
	// 没有残留临时文件。
	assertNoTemps(t, b.recvDir)
	if n := b.rcv.ActiveSessions(); n != 0 {
		t.Fatalf("完成后还有 %d 个进行中的会话", n)
	}
}

// ── 同名不覆盖：name (1).ext ────────────────────────────────────────────────

func TestLoopbackSameNameNoOverwrite(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B")
	a.pairWith(t, b)
	b.rcv = NewReceiver(ReceiverOptions{Dir: func() string { return b.recvDir }})
	b.rcv.Register(b.srv)

	for i, body := range []string{"first", "second", "third"} {
		src := writeFile(t, t.TempDir(), "doc.txt", []byte(body))
		if _, err := a.snd.SendFile(context.Background(), a.peerFor(b), src); err != nil {
			t.Fatalf("第 %d 次发送失败：%v", i+1, err)
		}
	}
	// 原文件没被覆盖。
	got, err := os.ReadFile(filepath.Join(b.recvDir, "doc.txt"))
	if err != nil || string(got) != "first" {
		t.Fatalf("doc.txt 被覆盖了：%q %v", got, err)
	}
	for name, want := range map[string]string{"doc (1).txt": "second", "doc (2).txt": "third"} {
		got, err := os.ReadFile(filepath.Join(b.recvDir, name))
		if err != nil || string(got) != want {
			t.Fatalf("%s 内容不对：%q %v", name, got, err)
		}
	}
	assertNoTemps(t, b.recvDir)
}

// ── 操作权限=禁止：明确拒绝并带原因，不落盘 ────────────────────────────────

func TestDeniedRejectedWithReason(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B")
	a.pairWith(t, b)
	b.rcv = NewReceiver(ReceiverOptions{
		Dir:    func() string { return b.recvDir },
		OpPerm: func() string { return "deny" },
	})
	b.rcv.Register(b.srv)

	src := writeFile(t, t.TempDir(), "secret.txt", []byte("blocked"))
	_, err := a.snd.SendFile(context.Background(), a.peerFor(b), src)
	if err == nil {
		t.Fatal("操作权限=禁止时应被拒绝")
	}
	if !strings.Contains(err.Error(), "permission denied") {
		t.Fatalf("拒绝原因应含 permission denied，得：%v", err)
	}
	// 直接调通道确认服务端返回的是带错误码的明确拒绝（不是超时）。
	resp, cerr := pair.Call(context.Background(), b.addr, a.ident, a.peerFor(b), pair.Request{
		Op: OpSend, Body: json.RawMessage(`{"phase":"offer","id":"x","name":"a.txt","size":1}`),
	})
	if cerr == nil || resp.OK {
		t.Fatalf("应返回明确拒绝，得 resp=%+v err=%v", resp, cerr)
	}
	if !strings.Contains(resp.Error, "permission denied") {
		t.Fatalf("响应错误文本应含 permission denied，得：%q", resp.Error)
	}
	// 没有任何文件落盘（连目录都不该有内容）。
	if entries, err := os.ReadDir(b.recvDir); err == nil {
		for _, e := range entries {
			t.Errorf("禁止状态下不应写入任何文件：%s", e.Name())
		}
	}
	// 发送端记了失败原因。
	trs := a.snd.List()
	if len(trs) == 0 || trs[len(trs)-1].Status != StatusFailed {
		t.Fatalf("发送端应记一条失败记录，得 %+v", trs)
	}
	if !strings.Contains(trs[len(trs)-1].Error, "permission denied") {
		t.Errorf("失败原因应含 permission denied，得 %q", trs[len(trs)-1].Error)
	}
}

// ── 原子写：中途失败删临时文件，不留半个文件 ────────────────────────────────

func TestAtomicFailRemovesTemp(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B")
	a.pairWith(t, b)

	// 注入：finish 的 fsync 失败。
	b.rcv = NewReceiver(ReceiverOptions{Dir: func() string { return b.recvDir }})
	b.rcv.syncFs = func(*os.File) error { return errors.New("模拟磁盘写满") }
	b.rcv.Register(b.srv)

	src := writeFile(t, t.TempDir(), "big.bin", bytes.Repeat([]byte("z"), 100))
	_, serr := a.snd.SendFile(context.Background(), a.peerFor(b), src)
	if serr == nil {
		t.Fatal("fsync 失败时应报错")
	}
	if !strings.Contains(serr.Error(), "err.transfer") && !strings.Contains(serr.Error(), "失败") {
		t.Errorf("错误应说明落盘失败，得 %v", serr)
	}
	// 接收目录里既没有成品，也没有 .part 残留。
	if _, err := os.Stat(filepath.Join(b.recvDir, "big.bin")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("失败后不该留下成品文件：%v", err)
	}
	assertNoTemps(t, b.recvDir)
	// 接收端若留了记录，状态必须是失败并带原因。
	if tr, ok := b.rcv.Get(lastID(t, a.snd)); ok {
		if tr.Status != StatusFailed || tr.Error == "" {
			t.Errorf("失败记录应为 failed 且带原因，得 %+v", tr)
		}
	}
	if n := b.rcv.ActiveSessions(); n != 0 {
		t.Fatalf("失败后仍留有 %d 个会话", n)
	}
}

// ── 中途取消：abort 后临时文件被删 ──────────────────────────────────────────

func TestAbortRemovesTemp(t *testing.T) {
	b := newNode(t, "B")
	// 手动走 offer + chunk 后发 abort。
	dir := b.recvDir
	body, _ := json.Marshal(payload{Phase: PhaseOffer, ID: "t1", Name: "half.bin", Size: 100})
	if _, err := b.rcv.Handle(context.Background(), body); err != nil {
		t.Fatal(err)
	}
	cb, _ := json.Marshal(payload{Phase: PhaseChunk, ID: "t1", Seq: 0, Data: base64.StdEncoding.EncodeToString([]byte("half"))})
	if _, err := b.rcv.Handle(context.Background(), cb); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) == 0 {
		t.Fatal("offer 后应有临时文件")
	}
	ab, _ := json.Marshal(payload{Phase: PhaseAbort, ID: "t1"})
	if _, err := b.rcv.Handle(context.Background(), ab); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("abort 后临时文件应删掉，仍有：%v", entries)
	}
	if tr, ok := b.rcv.Get("t1"); !ok || tr.Status != StatusFailed {
		t.Fatalf("abort 后应为 failed 记录，得 %+v ok=%v", tr, ok)
	}
}

// ── 未配对：握手被拒，不发任何数据 ──────────────────────────────────────────

func TestLoopbackUnpairedRejected(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B") // 不配对
	src := writeFile(t, t.TempDir(), "x.txt", []byte("hi"))
	if _, err := a.snd.SendFile(context.Background(), a.peerFor(b), src); err == nil {
		t.Fatal("未配对时发送应失败")
	}
	if _, err := os.Stat(b.recvDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("未配对时不该创建接收目录：%v", err)
	}
}

// ── 并发：多个 goroutine 同时发，-race 干净，不串内容 ────────────────────────

func TestConcurrentSend(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B")
	a.pairWith(t, b)

	const n = 8
	var wg sync.WaitGroup
	bodies := make([]string, n)
	for i := 0; i < n; i++ {
		bodies[i] = strings.Repeat(strconv.Itoa(i), 200)
		src := writeFile(t, t.TempDir(), "f"+strconv.Itoa(i)+".txt", []byte(bodies[i]))
		wg.Add(1)
		go func(src string) {
			defer wg.Done()
			if _, err := a.snd.SendFile(context.Background(), a.peerFor(b), src); err != nil {
				t.Errorf("并发发送失败：%v", err)
			}
		}(src)
	}
	wg.Wait()
	for i := 0; i < n; i++ {
		got, err := os.ReadFile(filepath.Join(b.recvDir, "f"+strconv.Itoa(i)+".txt"))
		if err != nil {
			t.Fatalf("第 %d 个文件没落盘：%v", i, err)
		}
		if string(got) != bodies[i] {
			t.Errorf("第 %d 个文件内容串了", i)
		}
	}
	assertNoTemps(t, b.recvDir)
}

// ── 小工具 ──────────────────────────────────────────────────────────────────

func assertNoTemps(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return
		}
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), tempPrefix) || strings.HasSuffix(e.Name(), tempSuffix) {
			t.Errorf("残留临时文件：%s", e.Name())
		}
	}
}

func lastID(t *testing.T, s *Sender) string {
	t.Helper()
	trs := s.List()
	if len(trs) == 0 {
		t.Fatal("发送端没有记录")
	}
	return trs[len(trs)-1].ID
}

// 记录时间戳形状（防止 FinishedAt 在完成/失败时漏写）。
func TestTransferTimestamps(t *testing.T) {
	a := newNode(t, "A")
	b := newNode(t, "B")
	a.pairWith(t, b)
	src := writeFile(t, t.TempDir(), "t.txt", []byte("x"))
	id, err := a.snd.SendFile(context.Background(), a.peerFor(b), src)
	if err != nil {
		t.Fatal(err)
	}
	tr, _ := a.snd.Get(id)
	if tr.FinishedAt == nil || time.Since(*tr.FinishedAt) > time.Minute {
		t.Errorf("FinishedAt 没写或不对：%+v", tr)
	}
}
