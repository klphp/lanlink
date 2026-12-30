package shared

import (
	"context"
	"encoding/base64"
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

// newStore 在临时目录建一个 Store，并把 home 指向临时家目录（避免碰真实用户目录）。
func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	home := t.TempDir()
	cfg := t.TempDir()
	s, err := New(cfg)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	s.SetHome(home)
	return s, home
}

// mkdir 在临时家目录下建一个目录，返回 ~/ 写法。
func mkdir(t *testing.T, home, rel string) string {
	t.Helper()
	abs := filepath.Join(home, filepath.FromSlash(rel))
	if err := os.MkdirAll(abs, 0o700); err != nil {
		t.Fatalf("mkdir %s: %v", abs, err)
	}
	return "~/" + rel
}

func TestEmptyWhenFileMissing(t *testing.T) {
	s, _ := newStore(t)
	got, err := s.List()
	if err != nil {
		t.Fatalf("文件不存在应无 error，得到 %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("首次启动应为空列表，得到 %v", got)
	}
	if _, err := os.Stat(s.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Get 不应主动写盘，%s 不应存在", s.Path())
	}
}

func TestAddListRoundTripAndBackup(t *testing.T) {
	s, home := newStore(t)
	dir := mkdir(t, home, "Docs/share")
	if err := s.Add(dir, AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	got, err := s.List()
	if err != nil || len(got) != 1 || got[0].Path != dir || got[0].Access != AccessRO {
		t.Fatalf("List 应返回一条 %s/ro，得到 %v err=%v", dir, got, err)
	}
	if err := s.SetAccess(dir, AccessRW); err != nil {
		t.Fatalf("SetAccess: %v", err)
	}
	// 第二次写入应留下 .bak（第一次没旧文件）
	if _, err := os.Stat(s.Path() + ".bak"); err != nil {
		t.Fatalf("应生成 .bak：%v", err)
	}
	info, err := os.Stat(s.Path())
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("shared.json 权限应为 0600，得到 %v err=%v", info.Mode().Perm(), err)
	}
	if err := s.Remove(dir); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	got, _ = s.List()
	if len(got) != 0 {
		t.Fatalf("Remove 后应为空，得到 %v", got)
	}
}

func TestAddValidation(t *testing.T) {
	s, home := newStore(t)
	dir := mkdir(t, home, "Docs/a")
	file := filepath.Join(home, "file.txt")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name   string
		path   string
		access string
		want   error
		field  string
	}{
		{"相对路径", "Docs/a", AccessRO, ErrBadPath, "~/"},
		{"空路径", "  ", AccessRO, ErrBadPath, "空"},
		{"目录不存在", "~/nope/none", AccessRO, ErrBadPath, "~/nope/none"},
		{"不是目录", "~/file.txt", AccessRO, ErrBadPath, "不是目录"},
		{"access 非法", dir, "maybe", ErrBadAccess, "access"},
		{"指到家目录之外", "~/../etc", AccessRO, ErrBadPath, "家目录之外"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := s.Add(c.path, c.access)
			if !errors.Is(err, c.want) {
				t.Fatalf("应为 %v，得到 %v", c.want, err)
			}
			if !strings.Contains(err.Error(), c.field) {
				t.Fatalf("错误文案应点名 %q，得到 %v", c.field, err)
			}
		})
	}
	// 重复路径
	if err := s.Add(dir, AccessRO); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(dir, AccessRW); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("重复路径应为 ErrDuplicate，得到 %v", err)
	}
}

func TestCorruptFileNotOverwritten(t *testing.T) {
	s, home := newStore(t)
	dir := mkdir(t, home, "Docs/x")
	if err := s.Add(dir, AccessRO); err != nil {
		t.Fatal(err)
	}
	bad := []byte("{\"dirs\": [{\"path\": \"~/Docs/x\", \"access\": \"ro\"}")
	if err := os.WriteFile(s.Path(), bad, 0o600); err != nil {
		t.Fatal(err)
	}
	// 改 mtime 确保重新解析
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(s.Path(), future, future)

	if _, err := s.List(); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("损坏文件应为 ErrCorrupt，得到 %v", err)
	}
	// 损坏时不得写入：文件字节不变
	after, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(bad) {
		t.Fatalf("损坏文件被覆盖了：%q", after)
	}
	// 损坏时 Add 也不写盘
	if err := s.Add(dir, AccessRW); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("损坏时 Add 应报 ErrCorrupt，得到 %v", err)
	}
	after2, _ := os.ReadFile(s.Path())
	if string(after2) != string(bad) {
		t.Fatalf("损坏时 Add 覆盖了原文件：%q", after2)
	}
}

func TestUnknownFieldsPreserved(t *testing.T) {
	s, home := newStore(t)
	dir := mkdir(t, home, "Docs/y")
	if err := os.MkdirAll(filepath.Dir(s.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"dirs": [], "futureField": {"a": 1}, "note": "keep me"}`
	if err := os.WriteFile(s.Path(), []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(dir, AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	after, err := os.ReadFile(s.Path())
	if err != nil {
		t.Fatal(err)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(after, &top); err != nil {
		t.Fatalf("写回的文件不是合法 JSON：%v", err)
	}
	var ff map[string]int
	if err := json.Unmarshal(top["futureField"], &ff); err != nil || ff["a"] != 1 {
		t.Fatalf("未知字段 futureField 丢了或值变了：%s", top["futureField"])
	}
	if string(top["note"]) != `"keep me"` {
		t.Fatalf("未知字段 note 丢了：%s", top["note"])
	}
}

func TestInvalidAccessInFileReportsField(t *testing.T) {
	s, _ := newStore(t)
	if err := os.MkdirAll(filepath.Dir(s.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	raw := `{"dirs":[{"path":"~/Docs/z","access":"maybe"}]}`
	_ = os.WriteFile(s.Path(), []byte(raw), 0o600)
	_, err := s.List()
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("应为 ErrCorrupt，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "access") || !strings.Contains(err.Error(), "~/Docs/z") {
		t.Fatalf("错误应点名 access 与路径，得到 %v", err)
	}
}

// setup 建 store + 服务 + 一个共享根（权限由参数定），返回服务与根路径。
func setup(t *testing.T, access string) (*Service, *Store, string, string) {
	t.Helper()
	s, home := newStore(t)
	root := mkdir(t, home, "Shared")
	if err := s.Add(root, access); err != nil {
		t.Fatal(err)
	}
	svc := NewService(s, ServiceOptions{OpPerm: func() string { return "allow" }, Name: func() string { return "NodeB" }})
	return svc, s, home, root
}

// TestAccessMatrix 权限矩阵：ro / rw / modify × 读 / 写 / 删。
func TestAccessMatrix(t *testing.T) {
	type want struct {
		read   bool
		write  bool
		remove bool
	}
	matrix := map[string]want{
		AccessRO:     {read: true, write: false, remove: false},
		AccessRW:     {read: true, write: true, remove: false},
		AccessModify: {read: true, write: true, remove: true},
	}
	for access, w := range matrix {
		t.Run(access, func(t *testing.T) {
			svc, _, home, root := setup(t, access)
			// 预置一个文件（绕过服务，直接写盘）
			abs := filepath.Join(home, "Shared", "seed.txt")
			if err := os.WriteFile(abs, []byte("seed-data"), 0o600); err != nil {
				t.Fatal(err)
			}
			// 读
			buf, _, _, err := svc.ReadChunk(root, "seed.txt", 0, 64)
			if w.read {
				if err != nil || string(buf) != "seed-data" {
					t.Fatalf("读应成功并返回 seed-data，得到 %q err=%v", buf, err)
				}
			} else if err == nil {
				t.Fatal("读应被拒")
			}
			// 写
			_, err = svc.WriteFile(root, "new.txt", []byte("hello"))
			if w.write {
				if err != nil {
					t.Fatalf("写应成功，得到 %v", err)
				}
				got, _ := os.ReadFile(filepath.Join(home, "Shared", "new.txt"))
				if string(got) != "hello" {
					t.Fatalf("写入内容不符：%q", got)
				}
			} else {
				if !errors.Is(err, ErrAccessDenied) {
					t.Fatalf("写应回 ErrAccessDenied，得到 %v", err)
				}
				if _, serr := os.Stat(filepath.Join(home, "Shared", "new.txt")); !errors.Is(serr, os.ErrNotExist) {
					t.Fatal("被拒绝的写不应落盘")
				}
			}
			// 删
			err = svc.Remove(root, "seed.txt")
			if w.remove {
				if err != nil {
					t.Fatalf("删应成功，得到 %v", err)
				}
				if _, serr := os.Stat(abs); !errors.Is(serr, os.ErrNotExist) {
					t.Fatal("删后文件应不存在")
				}
			} else {
				if !errors.Is(err, ErrAccessDenied) && !errors.Is(err, ErrBadRequest) {
					t.Fatalf("删应回 ErrAccessDenied，得到 %v", err)
				}
				if _, serr := os.Stat(abs); serr != nil {
					t.Fatal("被拒绝的删不应删除文件")
				}
			}
		})
	}
}

// TestSubdirNeedsModify 新建子目录只有 modify 允许（rw 写子目录应被拒）。
func TestSubdirNeedsModify(t *testing.T) {
	for _, access := range []string{AccessRO, AccessRW} {
		svc, _, home, root := setup(t, access)
		_, err := svc.WriteFile(root, "sub/a.txt", []byte("x"))
		if !errors.Is(err, ErrAccessDenied) {
			t.Fatalf("%s 新建子目录应回 ErrAccessDenied，得到 %v", access, err)
		}
		if _, serr := os.Stat(filepath.Join(home, "Shared", "sub")); !errors.Is(serr, os.ErrNotExist) {
			t.Fatalf("%s 被拒绝时不应创建子目录", access)
		}
	}
	svc, _, home, root := setup(t, AccessModify)
	if _, err := svc.WriteFile(root, "sub/a.txt", []byte("x")); err != nil {
		t.Fatalf("modify 应能建子目录：%v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "Shared", "sub", "a.txt")); err != nil {
		t.Fatalf("子目录文件应落盘：%v", err)
	}
}

// TestPathEscapeDotDot 拒绝 .. 逃出共享根。
func TestPathEscapeDotDot(t *testing.T) {
	svc, _, home, root := setup(t, AccessModify)
	if err := os.WriteFile(filepath.Join(home, "secret.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	bad := []string{"../secret.txt", "a/../../secret.txt", "/etc/passwd", "~/secret.txt", ".."}
	for _, rel := range bad {
		t.Run(rel, func(t *testing.T) {
			if _, _, _, err := svc.ReadChunk(root, rel, 0, 64); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("读 %q 应为 ErrPathEscape，得到 %v", rel, err)
			}
			if _, err := svc.WriteFile(root, rel, []byte("pwn")); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("写 %q 应为 ErrPathEscape，得到 %v", rel, err)
			}
			if err := svc.Remove(root, rel); !errors.Is(err, ErrPathEscape) && !errors.Is(err, ErrBadRequest) {
				t.Fatalf("删 %q 应为 ErrPathEscape，得到 %v", rel, err)
			}
		})
	}
	// 根外文件没被改动
	got, _ := os.ReadFile(filepath.Join(home, "secret.txt"))
	if string(got) != "top-secret" {
		t.Fatalf("共享根外文件被改动了：%q", got)
	}
}

// TestPathEscapeSymlink 符号链接指向共享根之外时拒绝读、写、删。
func TestPathEscapeSymlink(t *testing.T) {
	svc, _, home, root := setup(t, AccessModify)
	outside := filepath.Join(home, "outside")
	if err := os.MkdirAll(outside, 0o700); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(outside, "secret.txt")
	if err := os.WriteFile(secret, []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "Shared", "link.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("当前文件系统不支持符号链接：%v", err)
	}
	dirLink := filepath.Join(home, "Shared", "dlink")
	if err := os.Symlink(outside, dirLink); err != nil {
		t.Fatal(err)
	}

	for _, rel := range []string{"link.txt", "dlink/secret.txt"} {
		t.Run(rel, func(t *testing.T) {
			if _, _, _, err := svc.ReadChunk(root, rel, 0, 64); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("读符号链接 %q 应为 ErrPathEscape，得到 %v", rel, err)
			}
			if _, err := svc.WriteFile(root, rel, []byte("pwn")); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("写符号链接 %q 应为 ErrPathEscape，得到 %v", rel, err)
			}
			if err := svc.Remove(root, rel); !errors.Is(err, ErrPathEscape) {
				t.Fatalf("删符号链接 %q 应为 ErrPathEscape，得到 %v", rel, err)
			}
		})
	}
	got, _ := os.ReadFile(secret)
	if string(got) != "top-secret" {
		t.Fatalf("共享根外的文件被改动了：%q", got)
	}
}

// TestPathInsideSymlink 指向共享根内部的符号链接是允许的（不越界）。
func TestPathInsideSymlink(t *testing.T) {
	svc, _, home, root := setup(t, AccessModify)
	if err := os.WriteFile(filepath.Join(home, "Shared", "real.txt"), []byte("inside"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "Shared", "real.txt"), filepath.Join(home, "Shared", "alias.txt")); err != nil {
		t.Skipf("当前文件系统不支持符号链接：%v", err)
	}
	buf, _, _, err := svc.ReadChunk(root, "alias.txt", 0, 64)
	if err != nil || string(buf) != "inside" {
		t.Fatalf("指向根内的符号链接应可读，得到 %q err=%v", buf, err)
	}
}

// TestOpPermissionDeny opPermission=deny 时所有操作一律拒绝并带设备名。
func TestOpPermissionDeny(t *testing.T) {
	svc, _, home, root := setup(t, AccessModify)
	if err := os.WriteFile(filepath.Join(home, "Shared", "f.txt"), []byte("data"), 0o600); err != nil {
		t.Fatal(err)
	}
	svc.opPerm = func() string { return "deny" }

	if _, err := svc.handleList(context.Background(), nil); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("share.list 应回 ErrPermissionDenied，得到 %v", err)
	} else if !strings.Contains(err.Error(), "NodeB") || !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("拒绝文案应带设备名与「操作权限为禁止」，得到 %v", err)
	}
	body, _ := json.Marshal(payload{Phase: PhaseBegin, Root: root, Path: "f.txt"})
	if _, err := svc.handleRead(context.Background(), body); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("share.read 应回 ErrPermissionDenied，得到 %v", err)
	}
	wbody, _ := json.Marshal(payload{Phase: PhaseBegin, Root: root, Path: "g.txt", ID: "1", Size: 1})
	if _, err := svc.handleWrite(context.Background(), wbody); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("share.write 应回 ErrPermissionDenied，得到 %v", err)
	}
	dbody, _ := json.Marshal(payload{Root: root, Path: "f.txt"})
	if _, err := svc.handleDelete(context.Background(), dbody); !errors.Is(err, ErrPermissionDenied) {
		t.Fatalf("share.delete 应回 ErrPermissionDenied，得到 %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, "Shared", "f.txt")); err != nil {
		t.Fatal("deny 时不应删掉文件")
	}
}

// TestAtomicWriteFailureNoResidue 原子写中途失败（目标目录只读）不留临时文件。
func TestAtomicWriteFailureNoResidue(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out.txt")
	if err := writeFileAtomic(target, []byte("ok")); err != nil {
		t.Fatalf("正常写应成功：%v", err)
	}
	// 让 rename 失败：目标路径是个非空目录。
	blocked := filepath.Join(dir, "blocked")
	if err := os.MkdirAll(filepath.Join(blocked, "inner"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeFileAtomic(blocked, []byte("x")); err == nil {
		t.Fatal("目标是非空目录时应失败")
	}
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("失败后不应残留临时文件：%s", e.Name())
		}
	}
}

// TestConcurrentAccess 并发读写不 panic（配合 -race）。
func TestConcurrentAccess(t *testing.T) {
	svc, s, home, root := setup(t, AccessModify)
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			name := "c" + string(rune('a'+i)) + ".txt"
			_, _ = svc.WriteFile(root, name, []byte("data"))
			_, _, _, _ = svc.ReadChunk(root, name, 0, 64)
			_, _ = s.List()
		}(i)
	}
	wg.Wait()
	if _, err := os.Stat(filepath.Join(home, "Shared", "ca.txt")); err != nil {
		t.Fatalf("并发写后文件应存在：%v", err)
	}
}

// ── 两个真实节点回环 ──

// node 一个真实节点：身份、配对表、通道服务端、共享目录服务。
type node struct {
	dir   string
	ident *pair.Identity
	peers *pair.Peers
	srv   *pair.Server
	store *Store
	svc   *Service
	home  string
	id    string
	name  string
}

func newNode(t *testing.T, name string, opPerm string) *node {
	t.Helper()
	dir := t.TempDir()
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("OpenPeers: %v", err)
	}
	store, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	store.SetHome(home)
	svc := NewService(store, ServiceOptions{
		OpPerm: func() string { return opPerm },
		Name:   func() string { return name },
	})
	srv, err := pair.NewServer(ident, peers, pair.ServerOptions{Name: name, Port: -1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	svc.Register(srv)
	t.Cleanup(func() { _ = srv.Close() })
	return &node{dir: dir, ident: ident, peers: peers, srv: srv, store: store, svc: svc, home: home, id: ident.ID, name: name}
}

// pairNodes 让两个节点互配（写入彼此的配对表）。
func pairNodes(t *testing.T, a, b *node) {
	t.Helper()
	// 用 Add 把对方各自加进自己的配对表；Addr 用节点自己的监听端口。
	// peerOf(other) 返回「other 这个节点」的记录：b 的表里要放 a，a 的表里要放 b。
	if err := b.peers.Add(b.peerOf(a)); err != nil {
		t.Fatalf("b 添加 a: %v", err)
	}
	if err := a.peers.Add(a.peerOf(b)); err != nil {
		t.Fatalf("a 添加 b: %v", err)
	}
}

func (n *node) peerOf(other *node) pair.Peer {
	return pair.Peer{
		ID:     other.id,
		Name:   other.name,
		PubKey: base64.StdEncoding.EncodeToString(other.ident.PublicKey),
		Addr:   "127.0.0.1:" + itoa(other.srv.Port()),
	}
}

func itoa(i int) string {
	if i == 0 {
		return "0"
	}
	var b [20]byte
	p := len(b)
	for i > 0 {
		p--
		b[p] = byte('0' + i%10)
		i /= 10
	}
	return string(b[p:])
}

// TestLoopbackSuccess 两个真实节点：A 读 B 的共享目录并写入文件。
func TestLoopbackSuccess(t *testing.T) {
	a := newNode(t, "NodeA", "allow")
	b := newNode(t, "NodeB", "allow")
	root := mkdir(t, b.home, "Shared")
	if err := b.store.Add(root, AccessModify); err != nil {
		t.Fatal(err)
	}
	pairNodes(t, a, b)
	peer := a.peerOf(b)

	cli := NewClient(a.ident)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// share.list
	list, err := cli.List(ctx, peer)
	if err != nil || len(list) != 1 || list[0].Path != root || list[0].Access != AccessModify {
		t.Fatalf("List 应返回一条共享目录，得到 %v err=%v", list, err)
	}
	// share.write（分块）
	reply, err := cli.WriteFile(ctx, peer, root, "note.txt", "id-1", []byte("hello loopback"))
	if err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	if reply.Size != int64(len("hello loopback")) {
		t.Fatalf("写入字节数不符：%d", reply.Size)
	}
	got, err := os.ReadFile(filepath.Join(b.home, "Shared", "note.txt"))
	if err != nil || string(got) != "hello loopback" {
		t.Fatalf("B 端落盘内容不符：%q err=%v", got, err)
	}
	// share.read（分块）
	data, err := cli.ReadFile(ctx, peer, root, "note.txt")
	if err != nil || string(data) != "hello loopback" {
		t.Fatalf("ReadFile 内容不符：%q err=%v", data, err)
	}
	// 列目录
	ents, err := cli.ListDir(ctx, peer, root, "")
	if err != nil || len(ents) != 1 || ents[0].Name != "note.txt" {
		t.Fatalf("ListDir 应有 note.txt，得到 %v err=%v", ents, err)
	}
	// 删除
	if err := cli.Remove(ctx, peer, root, "note.txt"); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if _, err := os.Stat(filepath.Join(b.home, "Shared", "note.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("删除后文件应不存在")
	}
}

// TestLoopbackDeny deny 时远端请求被明确拒绝并带设备名。
func TestLoopbackDeny(t *testing.T) {
	a := newNode(t, "NodeA", "allow")
	b := newNode(t, "NodeB", "deny")
	root := mkdir(t, b.home, "Shared")
	if err := b.store.Add(root, AccessModify); err != nil {
		t.Fatal(err)
	}
	pairNodes(t, a, b)
	peer := a.peerOf(b)

	cli := NewClient(a.ident)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 对端把拒绝原因当作字符串带回（pair.Call 只保留 error 文本），按文案断言。
	isDenied := func(err error) bool {
		return err != nil && strings.Contains(err.Error(), "err.shared.permissionDenied")
	}
	if _, err := cli.List(ctx, peer); !isDenied(err) {
		t.Fatalf("deny 时 share.list 应回 err.shared.permissionDenied，得到 %v", err)
	} else if !strings.Contains(err.Error(), "NodeB") || !strings.Contains(err.Error(), "操作权限为禁止") {
		t.Fatalf("拒绝原因应带 NodeB 与「操作权限为禁止」，得到 %v", err)
	}
	if _, err := cli.WriteFile(ctx, peer, root, "x.txt", "id-2", []byte("x")); !isDenied(err) {
		t.Fatalf("deny 时 share.write 应回 err.shared.permissionDenied，得到 %v", err)
	}
	if err := cli.Remove(ctx, peer, root, "x.txt"); !isDenied(err) {
		t.Fatalf("deny 时 share.delete 应回 err.shared.permissionDenied，得到 %v", err)
	}
}

// 家目录外的绝对路径可以入库（共享目录允许家目录外）。
func TestAddOutsideHomeAbsolute(t *testing.T) {
	s, home := newStore(t)
	outer := filepath.Join(t.TempDir(), "shared-outer")
	if err := os.MkdirAll(outer, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(outer, AccessRO); err != nil {
		t.Fatalf("家目录外绝对路径应可入库，得到 %v", err)
	}
	list, err := s.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].Path != outer {
		t.Fatalf("应原样保存绝对路径，得到 %+v", list)
	}
	// 同一个目录的 ~/ 写法（家目录内）不重复
	inner := filepath.Join(home, "Docs")
	if err := os.MkdirAll(inner, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(inner, AccessRO); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(filepath.Join(home, "Docs")+string(filepath.Separator), AccessRW); !errors.Is(err, ErrDuplicate) {
		t.Fatalf("尾斜杠写法应视作重复，得到 %v", err)
	}
	// 家目录外不存在的目录报错并点名路径
	missing := filepath.Join(t.TempDir(), "nope")
	if err := s.Add(missing, AccessRO); !errors.Is(err, ErrBadPath) {
		t.Fatalf("目录不存在应为 ErrBadPath，得到 %v", err)
	}
	// ~/../ 越界写法仍拒
	if err := s.Add("~/../etc", AccessRO); !errors.Is(err, ErrBadPath) {
		t.Fatalf("~/../x 应仍被拒，得到 %v", err)
	}
}

// 家目录外共享目录也能读（absDir / resolve 接受绝对路径）。
func TestReadOutsideHomeAbsolute(t *testing.T) {
	s, _ := newStore(t)
	outer := filepath.Join(t.TempDir(), "shared-outer")
	if err := os.MkdirAll(outer, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(outer, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(outer, AccessRO); err != nil {
		t.Fatal(err)
	}
	abs, err := s.absDir(outer)
	if err != nil || abs != outer {
		t.Fatalf("absDir(%q) = %q, %v", outer, abs, err)
	}
	entry := Entry{Path: outer, Access: AccessRO}
	got, err := s.resolve(entry, "a.txt")
	if err != nil {
		t.Fatalf("resolve: %v", err)
	}
	want, werr := filepath.EvalSymlinks(filepath.Join(outer, "a.txt"))
	if werr != nil {
		want = filepath.Join(outer, "a.txt")
	}
	if got != want {
		t.Fatalf("resolve = %q，期望 %q", got, want)
	}
	// 逃逸仍拒
	if _, err := s.resolve(entry, "../a.txt"); !errors.Is(err, ErrPathEscape) {
		t.Fatalf(".. 应被拒，得到 %v", err)
	}
}
