package discovery

import "testing"

// 广播带 pport 时，发现到的设备要带上 PairPort（配对端口回退后靠它连得上）。
func TestAdvertisementPairPort(t *testing.T) {
	a := Advertisement{ID: "id-1", Name: "A", PairPort: 47599}
	kv, err := parseTXT(a.TXT())
	if err != nil {
		t.Fatalf("解析 TXT 失败：%v", err)
	}
	if kv.PairPort != 47599 {
		t.Fatalf("应解析出 PairPort=47599，得 %d", kv.PairPort)
	}
	b := Advertisement{ID: "id-1", Name: "A"}
	kv2, err := parseTXT(b.TXT())
	if err != nil {
		t.Fatalf("解析 TXT 失败：%v", err)
	}
	if kv2.PairPort != 0 {
		t.Fatalf("未带 pport 时应为 0，得 %d", kv2.PairPort)
	}
}
