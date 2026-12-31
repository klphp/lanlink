package pair

import (
	"context"
	"strconv"
	"testing"
	"time"
)

// 改名联动（AutoTrust.Consider）：已配对设备的名字在 peers.json 里是旧名，
// 发现层报上来新名时，Consider 应走一次 trust 握手把 Name 刷新过来，
// 且不改变「已配对」状态、不新增记录。
func TestAutoTrustConsiderRefreshesRenamedPeer(t *testing.T) {
	bID, _, bPair, bAddr := startPairingFor(t, "新名", 51011)
	aID, aPeers, _ := func() (*Identity, *Peers, *Pairing) {
		ident, peers, p, _ := startPairingFor(t, "A", 51012)
		return ident, peers, p
	}()
	_ = aID

	host, portStr, _ := splitHostPortForTest(bAddr)
	bPort, _ := strconv.Atoi(portStr)

	// 先在 A 侧写入一条已配对、但名字是「旧名」的记录（公钥取自真实握手结果）。
	at := NewAutoTrust(aID, aPeers, AutoTrustOptions{Name: "A", TrustPort: 51012})
	first, _, err := at.TrustOnce(context.Background(), bAddr, "")
	if err != nil {
		t.Fatalf("首次信任失败：%v", err)
	}
	if _, err := aPeers.Trust(Peer{ID: first.ID, Name: "旧名", PubKey: first.PubKey, Addr: first.Addr}); err != nil {
		t.Fatalf("改成旧名失败：%v", err)
	}
	if got, _ := aPeers.Get(bID.ID); got.Name != "旧名" {
		t.Fatalf("前置条件不成立：名字应为旧名，得到 %q", got.Name)
	}

	// 发现层报上来新名 → Consider 应刷新名字。
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	at.Consider(ctx, bID.ID, "新名", host, bPort)

	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if got, ok := aPeers.Get(bID.ID); ok && got.Name == "新名" {
			if got.PubKey != first.PubKey {
				t.Fatalf("改名刷新不应动公钥：%q != %q", got.PubKey, first.PubKey)
			}
			if !aPeers.IsPaired(bID.ID) {
				t.Fatal("改名刷新后仍应是已配对")
			}
			if n := len(aPeers.List()); n != 1 {
				t.Fatalf("改名不应新增记录，应有 1 条，得到 %d", n)
			}
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	got, _ := aPeers.Get(bID.ID)
	t.Fatalf("Consider 未刷新名字：peers.json 里仍是 %q", got.Name)
	_ = bPair
}

func splitHostPortForTest(addr string) (host, port string, err error) {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[:i], addr[i+1:], nil
		}
	}
	return "", "", nil
}
