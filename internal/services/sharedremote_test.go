package services

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
	"github.com/klphp/lanlink/internal/shared"
)

// remoteNode 一台「对方设备」：共享目录服务 + 可信通道 + 配对记录。
type remoteNode struct {
	ident  *pair.Identity
	peers  *pair.Peers
	srv    *pair.Server
	store  *shared.Store
	shared *shared.Service
	home   string
	name   string
}

func newRemoteNode(t *testing.T, name string, opPerm func() string) *remoteNode {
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
	store, err := shared.New(t.TempDir())
	if err != nil {
		t.Fatalf("shared.New: %v", err)
	}
	home := t.TempDir()
	store.SetHome(home)
	svc := shared.NewService(store, shared.ServiceOptions{
		OpPerm: opPerm,
		Name:   func() string { return name },
	})
	srv, err := pair.NewServer(ident, peers, pair.ServerOptions{Name: name, Port: -1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	svc.Register(srv)
	return &remoteNode{ident: ident, peers: peers, srv: srv, store: store, shared: svc, home: home, name: name}
}

// peerOf 让另一台设备把 n 记进配对表时用的记录。
func (n *remoteNode) peerOf() pair.Peer {
	return pair.Peer{
		ID:     n.ident.ID,
		Name:   n.name,
		PubKey: base64.StdEncoding.EncodeToString(n.ident.PublicKey),
		Addr:   "127.0.0.1:" + strconv.Itoa(n.srv.Port()),
	}
}

// remoteTestPair 建一台本机 service + 一台对方节点，双方互配。
func remoteTestPair(t *testing.T, opPerm func() string) (*LanlinkService, *remoteNode, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := settings.New(dir)
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("OpenPeers: %v", err)
	}
	node := newRemoteNode(t, "对方设备", opPerm)
	if err := peers.Add(node.peerOf()); err != nil {
		t.Fatalf("本机添加对方: %v", err)
	}
	if err := node.peers.Add(pair.Peer{
		ID:     ident.ID,
		Name:   "本机",
		PubKey: base64.StdEncoding.EncodeToString(ident.PublicKey),
		Addr:   "127.0.0.1:1",
	}); err != nil {
		t.Fatalf("对方添加本机: %v", err)
	}
	svc := NewLanlinkService(st, nil, nil, nil, nil, peers)
	svc.AttachPairing(ident, nil, "本机")
	return svc, node, node.ident.ID
}

// addSharedDir 在对方节点上登记一个共享目录并放进一个文件。
func addSharedDir(t *testing.T, n *remoteNode, access string, fileName, content string) string {
	t.Helper()
	sub := filepath.Join(n.home, "share-"+access)
	if err := os.MkdirAll(sub, 0o700); err != nil {
		t.Fatal(err)
	}
	if fileName != "" {
		if err := os.WriteFile(filepath.Join(sub, fileName), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	homePath, err := shared.ToHomePath(sub)
	if err != nil {
		t.Fatalf("ToHomePath: %v", err)
	}
	if err := n.store.Add(homePath, access); err != nil {
		t.Fatalf("store.Add: %v", err)
	}
	return homePath
}

func TestRemoteSharedDirsAndRead(t *testing.T) {
	svc, node, nodeID := remoteTestPair(t, func() string { return settings.OpPermissionAllow })
	root := addSharedDir(t, node, "ro", "hello.txt", "hi from peer")

	dirs, err := svc.RemoteSharedDirs(nodeID)
	if err != nil {
		t.Fatalf("RemoteSharedDirs: %v", err)
	}
	if len(dirs) != 1 || dirs[0].Path != root || dirs[0].Access != "ro" {
		t.Fatalf("共享目录列表不对：%+v", dirs)
	}
	ents, err := svc.RemoteListDir(nodeID, root, "")
	if err != nil {
		t.Fatalf("RemoteListDir: %v", err)
	}
	if len(ents) != 1 || ents[0].Name != "hello.txt" || ents[0].IsDir {
		t.Fatalf("目录项不对：%+v", ents)
	}
	data, err := svc.RemoteReadFile(nodeID, root, "hello.txt")
	if err != nil {
		t.Fatalf("RemoteReadFile: %v", err)
	}
	if string(data) != "hi from peer" {
		t.Fatalf("读回内容不对：%q", string(data))
	}
}

func TestRemoteSharedDenyRejectsAllFive(t *testing.T) {
	svc, node, nodeID := remoteTestPair(t, func() string { return settings.OpPermissionDeny })
	root := addSharedDir(t, node, "modify", "keep.txt", "unchanged")

	if _, err := svc.RemoteSharedDirs(nodeID); !errors.Is(err, shared.ErrPermissionDenied) {
		t.Fatalf("RemoteSharedDirs 应回 err.shared.permissionDenied，得到 %v", err)
	}
	if _, err := svc.RemoteListDir(nodeID, root, ""); !errors.Is(err, shared.ErrPermissionDenied) {
		t.Fatalf("RemoteListDir 应回 err.shared.permissionDenied，得到 %v", err)
	}
	if _, err := svc.RemoteReadFile(nodeID, root, "keep.txt"); !errors.Is(err, shared.ErrPermissionDenied) {
		t.Fatalf("RemoteReadFile 应回 err.shared.permissionDenied，得到 %v", err)
	}
	if err := svc.RemoteWriteFile(nodeID, root, "keep.txt", []byte("overwritten")); !errors.Is(err, shared.ErrPermissionDenied) {
		t.Fatalf("RemoteWriteFile 应回 err.shared.permissionDenied，得到 %v", err)
	}
	if err := svc.RemoteDelete(nodeID, root, "keep.txt"); !errors.Is(err, shared.ErrPermissionDenied) {
		t.Fatalf("RemoteDelete 应回 err.shared.permissionDenied，得到 %v", err)
	}
	// 对方共享目录一个字节没变。
	data, err := os.ReadFile(filepath.Join(node.home, "share-modify", "keep.txt"))
	if err != nil {
		t.Fatalf("对方文件读不了：%v", err)
	}
	if string(data) != "unchanged" {
		t.Fatalf("deny 下对方文件被改动了：%q", string(data))
	}
	ents, err := node.store.List()
	if err != nil {
		t.Fatalf("store.List: %v", err)
	}
	if len(ents) != 1 {
		t.Fatalf("deny 下对方共享表被改动了：%+v", ents)
	}
}

func TestRemoteSharedUnknownDevice(t *testing.T) {
	svc, _, _ := remoteTestPair(t, func() string { return settings.OpPermissionAllow })

	if _, err := svc.RemoteSharedDirs("no-such-device"); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("RemoteSharedDirs 未知设备应回 err.pair.notPaired，得到 %v", err)
	}
	if _, err := svc.RemoteListDir("", "root", ""); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("RemoteListDir 空设备 ID 应回 err.pair.notPaired，得到 %v", err)
	}
	if _, err := svc.RemoteReadFile("no-such-device", "root", "a.txt"); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("RemoteReadFile 未知设备应回 err.pair.notPaired，得到 %v", err)
	}
	if err := svc.RemoteWriteFile("no-such-device", "root", "a.txt", []byte("x")); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("RemoteWriteFile 未知设备应回 err.pair.notPaired，得到 %v", err)
	}
	if err := svc.RemoteDelete("no-such-device", "root", "a.txt"); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("RemoteDelete 未知设备应回 err.pair.notPaired，得到 %v", err)
	}
}

func TestRemoteSharedReadOnlyRejectsWriteAndDelete(t *testing.T) {
	svc, node, nodeID := remoteTestPair(t, func() string { return settings.OpPermissionAllow })
	root := addSharedDir(t, node, "ro", "a.txt", "read only")

	if err := svc.RemoteWriteFile(nodeID, root, "a.txt", []byte("nope")); !errors.Is(err, shared.ErrAccessDenied) {
		t.Fatalf("只读目录写入应回 err.shared.accessDenied，得到 %v", err)
	}
	if err := svc.RemoteDelete(nodeID, root, "a.txt"); !errors.Is(err, shared.ErrAccessDenied) {
		t.Fatalf("只读目录删除应回 err.shared.accessDenied，得到 %v", err)
	}
	data, err := os.ReadFile(filepath.Join(node.home, "share-ro", "a.txt"))
	if err != nil {
		t.Fatalf("对方文件读不了：%v", err)
	}
	if string(data) != "read only" {
		t.Fatalf("只读目录内容被改了：%q", string(data))
	}
}

func TestRemoteSharedRWAllowsWriteNotDelete(t *testing.T) {
	svc, node, nodeID := remoteTestPair(t, func() string { return settings.OpPermissionAllow })
	root := addSharedDir(t, node, "rw", "a.txt", "old")

	if err := svc.RemoteWriteFile(nodeID, root, "a.txt", []byte("new")); err != nil {
		t.Fatalf("读写目录写入应成功：%v", err)
	}
	data, err := os.ReadFile(filepath.Join(node.home, "share-rw", "a.txt"))
	if err != nil {
		t.Fatalf("对方文件读不了：%v", err)
	}
	if string(data) != "new" {
		t.Fatalf("写入内容不对：%q", string(data))
	}
	if err := svc.RemoteDelete(nodeID, root, "a.txt"); !errors.Is(err, shared.ErrAccessDenied) {
		t.Fatalf("读写目录删除应回 err.shared.accessDenied，得到 %v", err)
	}
	if _, err := os.Stat(filepath.Join(node.home, "share-rw", "a.txt")); err != nil {
		t.Fatalf("读写目录下文件不应被删掉：%v", err)
	}
}

func TestRemoteSharedModifyAllowsDelete(t *testing.T) {
	svc, node, nodeID := remoteTestPair(t, func() string { return settings.OpPermissionAllow })
	root := addSharedDir(t, node, "modify", "a.txt", "to delete")

	if err := svc.RemoteDelete(nodeID, root, "a.txt"); err != nil {
		t.Fatalf("全部权限目录删除应成功：%v", err)
	}
	if _, err := os.Stat(filepath.Join(node.home, "share-modify", "a.txt")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("文件应已被删掉，stat 得到 %v", err)
	}
}
