package main

import (
	"testing"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/tray"
)

// 托盘在线判定必须与设置页 / MCP 同口径：ListDevices() 说在线（含直连存活
// 探测兜底）就算在线，在线数也跟着它走。
func TestTrayDeviceStateFollowsListDevices(t *testing.T) {
	displays := map[string][]tray.Display{
		"DESKTOP": {{ID: "1", Label: "显示器 1"}},
	}
	peers := []pair.Peer{
		{ID: "ba0f", Name: "DESKTOP"},
		{ID: "3547", Name: "MacBook"},
	}
	// 情形：发现层没看到（mDNS 收不到应答），直连探测通过 → ListDevices 报 online=true；
	// 另有一台未配对设备在线 —— 它不出现在托盘里。
	devs, online := trayDeviceState([]services.Device{
		{ID: "ba0f", Name: "DESKTOP", Online: true, Paired: true},
		{ID: "3547", Name: "MacBook", Online: false, Paired: true},
		{ID: "aaaa", Name: "未配对", Online: true, Paired: false},
	}, peers, displays)

	if online != 1 {
		t.Fatalf("在线数应为 1（只算已配对里在线的那台），得 %d", online)
	}
	if len(devs) != 2 {
		t.Fatalf("托盘只列已配对设备，应 2 台，得 %d：%+v", len(devs), devs)
	}
	if devs[0].Name != "DESKTOP" || !devs[0].Online {
		t.Fatalf("探测通过的那台应判在线：%+v", devs[0])
	}
	if len(devs[0].Displays) != 1 || devs[0].Displays[0].Label != "显示器 1" {
		t.Fatalf("显示器列表应带上：%+v", devs[0].Displays)
	}
	if devs[1].Name != "MacBook" || devs[1].Online {
		t.Fatalf("离线设备仍是离线：%+v", devs[1])
	}
}

// 对端不在 ListDevices 里（例如刚被删除的旧记录）时不应误判在线，也不该漏在线数。
func TestTrayDeviceStateUnknownPeerIsOffline(t *testing.T) {
	devs, online := trayDeviceState(
		[]services.Device{{ID: "other", Name: "Other", Online: true, Paired: true}},
		[]pair.Peer{{ID: "ghost", Name: "Ghost"}},
		nil,
	)
	if online != 0 || len(devs) != 1 || devs[0].Online {
		t.Fatalf("ListDevices 里没有的设备应为离线：online=%d devs=%+v", online, devs)
	}
}

// 在线态变了指纹要跟着变，否则周期刷新不会重画菜单。
func TestTrayModelKeyChangesWithOnline(t *testing.T) {
	a := tray.Model{OnlineCount: 0, Devices: []tray.Device{{Name: "DESKTOP", Online: false}}}
	b := tray.Model{OnlineCount: 1, Devices: []tray.Device{{Name: "DESKTOP", Online: true}}}
	if trayModelKey(a) == trayModelKey(b) {
		t.Fatal("在线态变了，指纹应不同（否则周期刷新不会重画菜单）")
	}
	same := tray.Model{OnlineCount: 1, Devices: []tray.Device{{Name: "DESKTOP", Online: true}}}
	if trayModelKey(b) != trayModelKey(same) {
		t.Fatal("同一在线态指纹应相同")
	}
}
