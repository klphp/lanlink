package shared

import (
	"context"
	"encoding/base64"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// accessNode 一台共享服务节点（可注入操作权限 / 配置修改权限）。
type accessNode struct {
	ident *pair.Identity
	peers *pair.Peers
	srv   *pair.Server
	store *Store
	svc   *Service
	home  string
	name  string
}

func newAccessNode(t *testing.T, name string, opPerm func() string, configMode func() string) *accessNode {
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
		OpPerm:     opPerm,
		Name:       func() string { return name },
		ConfigMode: configMode,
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
	return &accessNode{ident: ident, peers: peers, srv: srv, store: store, svc: svc, home: home, name: name}
}

// peerOfFor 造「other 这台」的 peer 记录（给 client 用）。
func (n *accessNode) peerOfFor(other *accessNode) pair.Peer {
	return pair.Peer{
		ID:     other.ident.ID,
		Name:   other.name,
		PubKey: base64.StdEncoding.EncodeToString(other.ident.PublicKey),
		Addr:   "127.0.0.1:" + strconv.Itoa(other.srv.Port()),
	}
}

// setAccessPair 建两节点：cli（发起方）+ 被调方（注入两道门）。
func setAccessPair(t *testing.T, opPerm func() string, configMode func() string) (*accessNode, *accessNode) {
	t.Helper()
	cli := newAccessNode(t, "本机", func() string { return "allow" }, nil)
	tgt := newAccessNode(t, "对方设备", opPerm, configMode)
	// 互配：目标端要认得发起方的公钥（否则通道握手就拒）。
	if err := tgt.peers.Add(tgt.peerOfFor(cli)); err != nil {
		t.Fatalf("目标端添加发起方: %v", err)
	}
	if err := cli.peers.Add(cli.peerOfFor(tgt)); err != nil {
		t.Fatalf("发起方添加目标端: %v", err)
	}
	// 共享目录必须真实存在（Add 会校验目录存在且是目录）。
	if err := os.MkdirAll(filepath.Join(tgt.home, "Docs"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	return cli, tgt
}

func callSetAccess(t *testing.T, cli, tgt *accessNode, root, access string) error {
	t.Helper()
	c := NewClient(cli.ident)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return c.SetAccess(ctx, cli.peerOfFor(tgt), root, access)
}

// 正常改权限：ro → rw 落盘。
func TestSetAccessRemoteOK(t *testing.T) {
	cli, tgt := setAccessPair(t, func() string { return "allow" }, func() string { return "follow" })
	if err := tgt.store.Add("~/Docs", AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	if err := callSetAccess(t, cli, tgt, "~/Docs", AccessRW); err != nil {
		t.Fatalf("SetAccess: %v", err)
	}
	got, err := tgt.store.Lookup("~/Docs")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	if got.Access != AccessRW {
		t.Fatalf("权限应改成 %s，实际 %s", AccessRW, got.Access)
	}
}

// 操作权限=禁止：回 err.shared.permissionDenied，不落盘。
func TestSetAccessRemoteDeniedByOpPerm(t *testing.T) {
	cli, tgt := setAccessPair(t, func() string { return "deny" }, func() string { return "follow" })
	if err := tgt.store.Add("~/Docs", AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	err := callSetAccess(t, cli, tgt, "~/Docs", AccessModify)
	if err == nil || !strings.Contains(err.Error(), ErrPermissionDenied.Error()) {
		t.Fatalf("操作权限禁止应回 %v，实际 %v", ErrPermissionDenied, err)
	}
	e, _ := tgt.store.Lookup("~/Docs")
	if e.Access != AccessRO {
		t.Fatalf("被拒后权限不该变，实际 %s", e.Access)
	}
}

// 配置修改权限=自主（非跟随）：回 err.settings.notFollow，不落盘。
func TestSetAccessRemoteDeniedByConfigMode(t *testing.T) {
	cli, tgt := setAccessPair(t, func() string { return "allow" }, func() string { return "local" })
	if err := tgt.store.Add("~/Docs", AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	err := callSetAccess(t, cli, tgt, "~/Docs", AccessModify)
	if err == nil || !strings.Contains(err.Error(), ErrConfigNotFollow.Error()) {
		t.Fatalf("自主模式应回 %v，实际 %v", ErrConfigNotFollow, err)
	}
	e, _ := tgt.store.Lookup("~/Docs")
	if e.Access != AccessRO {
		t.Fatalf("被拒后权限不该变，实际 %s", e.Access)
	}
}

// 目录不在共享列表里：回 err.shared.notShared。
func TestSetAccessRemoteMissingRoot(t *testing.T) {
	cli, tgt := setAccessPair(t, func() string { return "allow" }, func() string { return "follow" })
	err := callSetAccess(t, cli, tgt, "~/Nope", AccessRW)
	if err == nil || !strings.Contains(err.Error(), ErrNotShared.Error()) {
		t.Fatalf("目录不存在应回 %v，实际 %v", ErrNotShared, err)
	}
}

// 权限取值非法：回 err.shared.badAccess。
func TestSetAccessRemoteBadAccess(t *testing.T) {
	cli, tgt := setAccessPair(t, func() string { return "allow" }, func() string { return "follow" })
	if err := tgt.store.Add("~/Docs", AccessRO); err != nil {
		t.Fatalf("Add: %v", err)
	}
	err := callSetAccess(t, cli, tgt, "~/Docs", "root")
	if err == nil || !strings.Contains(err.Error(), ErrBadAccess.Error()) {
		t.Fatalf("非法权限应回 %v，实际 %v", ErrBadAccess, err)
	}
	e, _ := tgt.store.Lookup("~/Docs")
	if e.Access != AccessRO {
		t.Fatalf("非法值不应改动权限，实际 %s", e.Access)
	}
}
