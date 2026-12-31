package mcp

import (
	"crypto/ed25519"
	"encoding/base64"
	"testing"

	"github.com/klphp/lanlink/internal/pair"
)

func testKey(seed byte) string {
	var s [ed25519.SeedSize]byte
	for i := range s {
		s[i] = seed + byte(i)
	}
	return base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(s[:]).Public().(ed25519.PublicKey))
}

// 已配对设备改名后，MCP 仍要能按新名解析到同一台设备（resolve 走 peers.json 的
// 最新名字），并保持按 ID 的精确匹配优先。
func TestResolveByNewNameAfterRename(t *testing.T) {
	p, err := pair.OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("打开 peers 失败：%v", err)
	}
	key := testKey(3)
	if _, err := p.Trust(pair.Peer{ID: "id-1", Name: "旧名", PubKey: key, Addr: "192.168.0.9:47531"}); err != nil {
		t.Fatalf("写入配对记录失败：%v", err)
	}
	// 改名（公钥一致）。
	if _, err := p.Trust(pair.Peer{ID: "id-1", Name: "新名", PubKey: key, Addr: "192.168.0.9:47531"}); err != nil {
		t.Fatalf("改名刷新失败：%v", err)
	}

	s := &Service{Peers: p}
	got, local, err := s.resolve("新名")
	if err != nil || local {
		t.Fatalf("按新名应解析到已配对设备：local=%v err=%v", local, err)
	}
	if got.ID != "id-1" {
		t.Errorf("按新名应命中 id-1，得到 %q", got.ID)
	}
	if _, _, err := s.resolve("旧名"); err == nil {
		t.Error("旧名已不在 peers.json 里，应报未知设备")
	}
	got, _, err = s.resolve("id-1")
	if err != nil || got.Name != "新名" {
		t.Errorf("按设备 ID 应仍能解析到改名后的设备：%+v err=%v", got, err)
	}
}
