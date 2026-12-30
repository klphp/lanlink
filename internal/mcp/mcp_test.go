package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/discovery"
	"github.com/klphp/lanlink/internal/pair"
)

// ── 本机工具（node 留空）──────────────────────────────────────────

func localForTest() *Local {
	return &Local{
		Host:    "test-host",
		Now:     func() time.Time { return time.Unix(1700000000, 0).UTC() },
		LogPath: func() string { return "" },
	}
}

func TestLocalExecArgv(t *testing.T) {
	l := localForTest()
	out, err := l.Exec(context.Background(), ExecIn{Argv: []string{"/bin/echo", "hello", "mcp"}})
	if err != nil {
		t.Fatalf("exec 失败: %v", err)
	}
	if out.RC != 0 {
		t.Fatalf("rc=%d，期望 0", out.RC)
	}
	if strings.TrimSpace(out.Stdout) != "hello mcp" {
		t.Fatalf("stdout=%q，期望 %q", out.Stdout, "hello mcp")
	}
	if out.Host != "test-host" {
		t.Fatalf("host=%q，期望 test-host", out.Host)
	}
	if out.At == "" {
		t.Fatal("缺 UTC 时间戳字段 at")
	}
}

func TestLocalExecArgvNoShellSplitting(t *testing.T) {
	l := localForTest()
	// 含空格与分号的参数原样传给程序；如果走了 shell，会被拆成多条命令。
	out, err := l.Exec(context.Background(), ExecIn{
		Argv: []string{"/bin/echo", "a b", "; echo injected"},
	})
	if err != nil {
		t.Fatalf("exec 失败: %v", err)
	}
	if got := strings.TrimSpace(out.Stdout); got != "a b ; echo injected" {
		t.Fatalf("stdout=%q，参数被 shell 改写了", got)
	}
}

func TestLocalExecNonZeroIsNormalResult(t *testing.T) {
	l := localForTest()
	out, err := l.Exec(context.Background(), ExecIn{
		Argv: []string{"/bin/sh", "-c", "echo boom >&2; exit 7"},
	})
	if err != nil {
		t.Fatalf("rc≠0 应作为正常结果返回，不该报错: %v", err)
	}
	if out.RC != 7 {
		t.Fatalf("rc=%d，期望 7", out.RC)
	}
	if !strings.Contains(out.Stderr, "boom") {
		t.Fatalf("stderr=%q，期望含 boom", out.Stderr)
	}
}

func TestLocalExecEmptyArgv(t *testing.T) {
	l := localForTest()
	if _, err := l.Exec(context.Background(), ExecIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 argv 应返回 %s，实际 %v", ErrInvalidArgument, err)
	}
}

func TestLocalExecTruncates(t *testing.T) {
	l := localForTest()
	// 输出约 120KB（超过 64KB 上限）。
	out, err := l.Exec(context.Background(), ExecIn{
		Argv: []string{"/bin/sh", "-c", "i=0; while [ $i -lt 2000 ]; do printf '012345678901234567890123456789012345678901234567890123456789\\n'; i=$((i+1)); done"},
	})
	if err != nil {
		t.Fatalf("exec 失败: %v", err)
	}
	if !out.Truncated {
		t.Fatal("期望 truncated=true")
	}
	if len(out.Stdout) > MaxOutputBytes {
		t.Fatalf("stdout 长 %d 字节，超过上限 %d", len(out.Stdout), MaxOutputBytes)
	}
	if out.TotalBytes <= MaxOutputBytes {
		t.Fatalf("total_bytes=%d，期望大于上限", out.TotalBytes)
	}
}

func TestLocalFSReadOffsetLimit(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sample.txt")
	if err := os.WriteFile(p, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := localForTest()

	out, err := l.FSRead(FSReadIn{Path: p, Offset: 3, Limit: 4})
	if err != nil {
		t.Fatalf("fs.read 失败: %v", err)
	}
	if out.Content != "3456" {
		t.Fatalf("content=%q，期望 %q", out.Content, "3456")
	}
	if out.Size != 10 {
		t.Fatalf("size=%d，期望 10", out.Size)
	}
	if out.EOF {
		t.Fatal("中段读取不该是 EOF")
	}

	// 读到尾部以上 → EOF 且内容为空。
	out, err = l.FSRead(FSReadIn{Path: p, Offset: 10})
	if err != nil {
		t.Fatalf("fs.read 失败: %v", err)
	}
	if !out.EOF || out.Content != "" {
		t.Fatalf("越界读取应为 EOF 且空内容，实际 eof=%v content=%q", out.EOF, out.Content)
	}
}

func TestLocalFSReadLossy(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bin.dat")
	if err := os.WriteFile(p, []byte{0xff, 0xfe, 'a'}, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := localForTest().FSRead(FSReadIn{Path: p})
	if err != nil {
		t.Fatalf("fs.read 失败: %v", err)
	}
	if !out.Lossy {
		t.Fatal("非法 UTF-8 应标 lossy=true")
	}
}

func TestLocalFSGrep(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "a.txt")
	if err := os.WriteFile(p, []byte("alpha\nbeta\nalpha again\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l := localForTest()
	out, err := l.FSGrep(FSGrepIn{Pattern: "alpha", Path: p, MaxResults: 1})
	if err != nil {
		t.Fatalf("fs.grep 失败: %v", err)
	}
	if len(out.Matches) != 1 {
		t.Fatalf("命中 %d 条，期望 1（max_results=1）", len(out.Matches))
	}
	if out.Matches[0].Line != 1 || out.Matches[0].Text != "alpha" {
		t.Fatalf("命中内容不一致: %+v", out.Matches[0])
	}
	if !out.Truncated {
		t.Fatal("有后续命中时应标 truncated")
	}

	out, err = l.FSGrep(FSGrepIn{Pattern: "alpha", Path: p, Glob: "*.md"})
	if err != nil {
		t.Fatalf("fs.grep 失败: %v", err)
	}
	if len(out.Matches) != 0 {
		t.Fatalf("glob 不匹配时不应有命中，实际 %d 条", len(out.Matches))
	}
}

func TestLocalLogRead(t *testing.T) {
	l := localForTest()
	if _, err := l.LogRead(FSReadIn{}); err == nil || !strings.Contains(err.Error(), ErrLogUnavailable) {
		t.Fatalf("无日志文件时应返回 %s，实际 %v", ErrLogUnavailable, err)
	}
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")
	if err := os.WriteFile(p, []byte("line1\nline2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	l.LogPath = func() string { return p }
	out, err := l.LogRead(FSReadIn{Offset: 6, Limit: 5})
	if err != nil {
		t.Fatalf("log.read 失败: %v", err)
	}
	if out.Content != "line2" {
		t.Fatalf("content=%q，期望 line2", out.Content)
	}
}

// ── Service：本机 / 未知 node / 分页透传 ───────────────────────────

func TestServiceLocalPath(t *testing.T) {
	svc := &Service{Local: localForTest()}
	out, err := svc.Exec(context.Background(), ExecIn{Argv: []string{"/bin/echo", "via-service"}})
	if err != nil {
		t.Fatalf("本机 exec 失败: %v", err)
	}
	if strings.TrimSpace(out.Stdout) != "via-service" {
		t.Fatalf("stdout=%q", out.Stdout)
	}
}

func TestServiceUnknownNode(t *testing.T) {
	svc := &Service{Local: localForTest()}
	_, err := svc.Exec(context.Background(), ExecIn{Node: "no-such-device", Argv: []string{"/bin/echo"}})
	if err == nil {
		t.Fatal("未知 node 应报错")
	}
	if !strings.Contains(err.Error(), ErrUnknownNode) {
		t.Fatalf("错误里应有 %s，实际: %v", ErrUnknownNode, err)
	}
}

// fakeCaller 记录请求原样转发，用来验证参数没被改写。
type fakeCaller struct {
	op   string
	body []byte
	err  error
}

func (f *fakeCaller) Call(_ context.Context, op string, in any, _ any) error {
	f.op = op
	f.body, _ = json.Marshal(in)
	return f.err
}

func peersWith(t *testing.T, p pair.Peer) *pair.Peers {
	t.Helper()
	dir := t.TempDir()
	if _, err := discovery.LoadOrCreateDeviceID(dir); err != nil {
		t.Fatalf("device-id: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("OpenPeers: %v", err)
	}
	if err := peers.Add(p); err != nil {
		t.Fatalf("Add: %v", err)
	}
	return peers
}

func TestServiceForwardsPagingToPeer(t *testing.T) {
	fc := &fakeCaller{}
	svc := &Service{
		Local: localForTest(),
		Peers: peersWith(t, pair.Peer{ID: "peer-1", Name: "dev-a", PubKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), Addr: "127.0.0.1:1"}),
		NewCaller: func(pair.Peer) Caller {
			return fc
		},
	}
	if _, err := svc.FSRead(context.Background(), FSReadIn{Node: "dev-a", Path: "/tmp/x", Offset: 4096, Limit: 512}); err != nil {
		t.Fatalf("FSRead: %v", err)
	}
	if fc.op != OpFSRead {
		t.Fatalf("op=%q，期望 %q", fc.op, OpFSRead)
	}
	var got FSReadIn
	if err := json.Unmarshal(fc.body, &got); err != nil {
		t.Fatalf("请求体不是 JSON: %v", err)
	}
	if got.Offset != 4096 || got.Limit != 512 || got.Path != "/tmp/x" {
		t.Fatalf("分页参数没原样传到对端: %+v", got)
	}
}

// ── 真实回环：两个节点用 pair 通道互连，被请求方按操作权限自动应答 ──

type loopback struct {
	identA  *pair.Identity
	peersA  *pair.Peers
	port    int
	serverB *pair.Server
}

func newLoopback(t *testing.T, permB string) *loopback {
	t.Helper()
	dirA, dirB := t.TempDir(), t.TempDir()
	if _, err := discovery.LoadOrCreateDeviceID(dirA); err != nil {
		t.Fatalf("device-id A: %v", err)
	}
	if _, err := discovery.LoadOrCreateDeviceID(dirB); err != nil {
		t.Fatalf("device-id B: %v", err)
	}
	identA, err := pair.LoadOrCreateIdentity(dirA)
	if err != nil {
		t.Fatalf("identity A: %v", err)
	}
	identB, err := pair.LoadOrCreateIdentity(dirB)
	if err != nil {
		t.Fatalf("identity B: %v", err)
	}
	peersA, err := pair.OpenPeers(dirA)
	if err != nil {
		t.Fatalf("peers A: %v", err)
	}
	peersB, err := pair.OpenPeers(dirB)
	if err != nil {
		t.Fatalf("peers B: %v", err)
	}

	srvB, err := pair.NewServer(identB, peersB, pair.ServerOptions{Name: "nodeB", Port: -1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srvB.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = srvB.Close() })
	port := srvB.Port()

	pubA := base64.StdEncoding.EncodeToString(identA.PublicKey)
	pubB := base64.StdEncoding.EncodeToString(identB.PublicKey)
	addrB := "127.0.0.1:" + itoa(port)
	if err := peersA.Add(pair.Peer{ID: identB.ID, Name: "nodeB", PubKey: pubB, Addr: addrB}); err != nil {
		t.Fatalf("peersA.Add: %v", err)
	}
	if err := peersB.Add(pair.Peer{ID: identA.ID, Name: "nodeA", PubKey: pubA, Addr: addrB}); err != nil {
		t.Fatalf("peersB.Add: %v", err)
	}

	rs := &RemoteServer{
		Local:  &Local{Host: "nodeB"},
		Name:   func() string { return "nodeB" },
		OpPerm: func() string { return permB },
		Log:    slog.Default(),
	}
	rs.Register(srvB)

	return &loopback{identA: identA, peersA: peersA, port: port, serverB: srvB}
}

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

func (l *loopback) service() *Service {
	return &Service{
		Local: &Local{Host: "nodeA"},
		Peers: l.peersA,
		Ident: l.identA,
		Log:   slog.Default(),
	}
}

func TestRemoteDeniedByOpPermission(t *testing.T) {
	lb := newLoopback(t, "deny")
	svc := lb.service()
	_, err := svc.Exec(context.Background(), ExecIn{Node: "nodeB", Argv: []string{"/bin/echo", "x"}})
	if err == nil {
		t.Fatal("被请求方操作权限为禁止时应拒绝")
	}
	if !strings.Contains(err.Error(), ErrPermissionDenied) {
		t.Fatalf("错误里应有 %s，实际: %v", ErrPermissionDenied, err)
	}
	if !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("错误文案应写明原因，实际: %v", err)
	}
}

func TestRemoteAllowed(t *testing.T) {
	lb := newLoopback(t, "allow")
	svc := lb.service()
	out, err := svc.Exec(context.Background(), ExecIn{Node: "nodeB", Argv: []string{"/bin/echo", "remote-ok"}})
	if err != nil {
		t.Fatalf("已配对 + 允许时应成功: %v", err)
	}
	if strings.TrimSpace(out.Stdout) != "remote-ok" {
		t.Fatalf("stdout=%q", out.Stdout)
	}
	if out.Host != "nodeB" {
		t.Fatalf("host=%q，期望 nodeB", out.Host)
	}
}

func TestRemoteFSReadPaging(t *testing.T) {
	lb := newLoopback(t, "allow")
	dir := t.TempDir()
	p := filepath.Join(dir, "remote.txt")
	if err := os.WriteFile(p, []byte("0123456789"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc := lb.service()
	out, err := svc.FSRead(context.Background(), FSReadIn{Node: "nodeB", Path: p, Offset: 2, Limit: 3})
	if err != nil {
		t.Fatalf("跨机 fs.read 失败: %v", err)
	}
	if out.Content != "234" || out.Size != 10 {
		t.Fatalf("跨机分页读结果不对: content=%q size=%d", out.Content, out.Size)
	}
}

func TestNodeListLocalOnly(t *testing.T) {
	svc := &Service{Local: localForTest()}
	out := svc.NodeList(context.Background())
	if len(out.Nodes) != 1 || !out.Nodes[0].Local {
		t.Fatalf("只有本机时应有 1 条本机节点: %+v", out.Nodes)
	}
	if len(out.Nodes[0].Tools) != 23 {
		t.Fatalf("工具清单应有 23 个（第四批后 21 + 第五批 2），实际 %d", len(out.Nodes[0].Tools))
	}
}
