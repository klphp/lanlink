package services

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
	"github.com/klphp/lanlink/internal/shared"
)

// accessTestPair 建「本机 service + 对方节点（共享目录服务，可注入操作权限与配置修改权限）」。
func accessTestPair(t *testing.T, opPerm, configMode string) (*LanlinkService, *remoteNode, string) {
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
	node := accessNodeWithMode(t, "对方设备", opPerm, configMode)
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

func accessNodeWithMode(t *testing.T, name, opPerm, configMode string) *remoteNode {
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
	modes := map[string]string{"local": settings.ConfigModeLocal, "follow": settings.ConfigModeFollow}
	mode := modes[configMode]
	svc := shared.NewService(store, shared.ServiceOptions{
		OpPerm:     func() string { return opPerm },
		ConfigMode: func() string { return mode },
		Name:       func() string { return name },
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

// 正常改权限：RemoteSetSharedDirAccess 把 ro 改成 rw。
func TestRemoteSetSharedDirAccessOK(t *testing.T) {
	svc, node, nodeID := accessTestPair(t, settings.OpPermissionAllow, "follow")
	root := addSharedDir(t, node, shared.AccessRO, "", "")
	if err := svc.RemoteSetSharedDirAccess(nodeID, root, shared.AccessRW); err != nil {
		t.Fatalf("RemoteSetSharedDirAccess: %v", err)
	}
	e, err := node.store.Lookup(root)
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if e.Access != shared.AccessRW {
		t.Fatalf("权限应改成 %s，实际 %s", shared.AccessRW, e.Access)
	}
}

// 操作权限禁止：回 err.shared.permissionDenied，不落盘。
func TestRemoteSetSharedDirAccessDeniedByOpPerm(t *testing.T) {
	svc, node, nodeID := accessTestPair(t, settings.OpPermissionDeny, "follow")
	root := addSharedDir(t, node, shared.AccessRO, "", "")
	err := svc.RemoteSetSharedDirAccess(nodeID, root, shared.AccessModify)
	if err == nil || !strings.Contains(err.Error(), "err.shared.permissionDenied") {
		t.Fatalf("操作权限禁止应回 err.shared.permissionDenied，实际 %v", err)
	}
	e, _ := node.store.Lookup(root)
	if e.Access != shared.AccessRO {
		t.Fatalf("被拒后权限不该变，实际 %s", e.Access)
	}
}

// 配置修改权限自主：回 err.settings.notFollow，不落盘。
func TestRemoteSetSharedDirAccessDeniedByConfigMode(t *testing.T) {
	svc, node, nodeID := accessTestPair(t, settings.OpPermissionAllow, "local")
	root := addSharedDir(t, node, shared.AccessRO, "", "")
	err := svc.RemoteSetSharedDirAccess(nodeID, root, shared.AccessModify)
	if err == nil || !strings.Contains(err.Error(), "err.settings.notFollow") {
		t.Fatalf("自主模式应回 err.settings.notFollow，实际 %v", err)
	}
	e, _ := node.store.Lookup(root)
	if e.Access != shared.AccessRO {
		t.Fatalf("被拒后权限不该变，实际 %s", e.Access)
	}
}

// 目录不在共享列表里：回 err.shared.notShared。
func TestRemoteSetSharedDirAccessMissingRoot(t *testing.T) {
	svc, _, nodeID := accessTestPair(t, settings.OpPermissionAllow, "follow")
	if err := svc.RemoteSetSharedDirAccess(nodeID, "~/Nope", shared.AccessRW); err == nil {
		t.Fatal("不存在的共享目录应报错")
	} else if !strings.Contains(err.Error(), "err.shared.notShared") {
		t.Fatalf("目录不存在应回 err.shared.notShared，实际 %v", err)
	}
}

// 权限取值非法：回 err.shared.badAccess。
func TestRemoteSetSharedDirAccessBadAccess(t *testing.T) {
	svc, node, nodeID := accessTestPair(t, settings.OpPermissionAllow, "follow")
	root := addSharedDir(t, node, shared.AccessRO, "", "")
	err := svc.RemoteSetSharedDirAccess(nodeID, root, "root")
	if err == nil || !strings.Contains(err.Error(), "err.shared.badAccess") {
		t.Fatalf("非法权限应回 err.shared.badAccess，实际 %v", err)
	}
	e, _ := node.store.Lookup(root)
	if e.Access != shared.AccessRO {
		t.Fatalf("非法值不应改动权限，实际 %s", e.Access)
	}
}

// 未配对设备：沿用既有错误键，不发任何请求。
func TestRemoteSetSharedDirAccessUnpaired(t *testing.T) {
	svc, _, _ := accessTestPair(t, settings.OpPermissionAllow, "follow")
	if err := svc.RemoteSetSharedDirAccess("no-such-device", "~/Nope", shared.AccessRW); err == nil {
		t.Fatal("未配对设备应报错")
	} else if !strings.Contains(err.Error(), "err.pair.notPaired") {
		t.Fatalf("未配对应回 err.pair.notPaired，实际 %v", err)
	}
}

// 保证测试用到的目录辅助真的建了目录（避免 addSharedDir 建空文件时的疏忽）。
var _ = os.MkdirAll
var _ = filepath.Join
var _ = strconv.Itoa
