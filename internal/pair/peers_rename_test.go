package pair

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"testing"
)

func testPub(t *testing.T, seed byte) string {
	t.Helper()
	var s [ed25519.SeedSize]byte
	for i := range s {
		s[i] = seed + byte(i)
	}
	return base64.StdEncoding.EncodeToString(ed25519.NewKeyFromSeed(s[:]).Public().(ed25519.PublicKey))
}

// 改名联动：同一设备 ID、公钥一致时，Trust 应把 peers.json 里的 Name 刷新成新名，
// 且不重走「新增」（added=false，PairedAt 不动）；公钥不一致时不碰名字并回 ErrKeyChanged。
func TestPeersTrustRefreshesNameOnlyWhenKeyMatches(t *testing.T) {
	dir := t.TempDir()
	p, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("打开 peers 失败：%v", err)
	}
	keyA := testPub(t, 1)
	if added, err := p.Trust(Peer{ID: "id-1", Name: "旧名", PubKey: keyA, Addr: "192.168.0.9:47531"}); err != nil || !added {
		t.Fatalf("首次信任应新增：added=%v err=%v", added, err)
	}
	before, _ := p.Get("id-1")

	// 公钥一致、名字变了 → 只刷新名字。
	added, err := p.Trust(Peer{ID: "id-1", Name: "新名", PubKey: keyA, Addr: before.Addr})
	if err != nil {
		t.Fatalf("改名刷新报错：%v", err)
	}
	if added {
		t.Error("已配对的设备改名应 added=false（不是新增）")
	}
	after, _ := p.Get("id-1")
	if after.Name != "新名" {
		t.Errorf("peers.json 的名字应刷新为新名，得到 %q", after.Name)
	}
	if after.PairedAt != before.PairedAt {
		t.Errorf("改名不应动 PairedAt：%v → %v", before.PairedAt, after.PairedAt)
	}
	if after.PubKey != keyA {
		t.Errorf("改名不应动公钥：%q", after.PubKey)
	}

	// 公钥不一致 → 拒绝，名字保持原样。
	keyB := testPub(t, 2)
	if _, err := p.Trust(Peer{ID: "id-1", Name: "冒名", PubKey: keyB}); !errors.Is(err, ErrKeyChanged) {
		t.Fatalf("公钥不一致应回 ErrKeyChanged，得到 %v", err)
	}
	final, _ := p.Get("id-1")
	if final.Name != "新名" {
		t.Errorf("公钥不一致时名字不应被改，得到 %q", final.Name)
	}

	// 重新打开（落盘后再读）：名字仍是新名。
	p2, err := OpenPeers(dir)
	if err != nil {
		t.Fatalf("重开 peers 失败：%v", err)
	}
	got, ok := p2.Get("id-1")
	if !ok || got.Name != "新名" {
		t.Errorf("落盘后的名字应为新名，得到 %+v (ok=%v)", got, ok)
	}
}
