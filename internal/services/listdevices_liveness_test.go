package services

import (
	"testing"

	"github.com/klphp/lanlink/internal/pair"
)

// 发现层没有这台（mDNS 收不到应答，设备表里一条都没有）时，直连存活探测通过
// → ListDevices 报 online=true。托盘按同一口径取用（trayDeviceState 认
// Device.Online），两边结论一致。
func TestListDevicesOnlineFromLivenessWhenDiscoveryMisses(t *testing.T) {
	svc, _, _, peers := newTestService(t)
	// 发现层为空（nil 与「List() 空」在 ListDevices 里是同一分支）。
	svc.disc = nil

	if err := peers.Add(pair.Peer{ID: "peer-1", Name: "DESKTOP", PubKey: testPubKey, Addr: "192.168.10.12:47531"}); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.AttachLiveness(func(id string) bool { return id == "peer-1" })

	list := svc.ListDevices()
	if len(list) != 1 || list[0].ID != "peer-1" {
		t.Fatalf("应列出已配对设备 1 台：%+v", list)
	}
	if !list[0].Online {
		t.Fatalf("直连探测通过时应判在线：%+v", list[0])
	}

	// 探测不通过时回到离线，不能一直报在线。
	svc.AttachLiveness(func(string) bool { return false })
	if got := svc.ListDevices(); got[0].Online {
		t.Fatalf("探测不通过时应离线：%+v", got[0])
	}
}
