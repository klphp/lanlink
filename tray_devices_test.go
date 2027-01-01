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
		"ba0f": {{ID: "1", Label: "显示器 1"}},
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
	if devs[0].ID != "ba0f" || devs[1].ID != "3547" {
		t.Fatalf("每台设备都要带 ID（托盘回调按 ID 命中）：%+v", devs)
	}
}

// 改名联动：对方改名后 ListDevices() 报上新名，托盘（走同一个 trayDeviceState）
// 显示名必须跟着变，在线数不变，且设备 ID 不变（点它的动作仍能命中）。
func TestTrayDeviceStateFollowsRename(t *testing.T) {
	peers := []pair.Peer{{ID: "ba0f", Name: "旧名"}}

	before, onlineBefore := trayDeviceState(
		[]services.Device{{ID: "ba0f", Name: "旧名", Online: true, Paired: true}}, peers, nil)
	after, onlineAfter := trayDeviceState(
		[]services.Device{{ID: "ba0f", Name: "新名", Online: true, Paired: true}}, peers, nil)

	if onlineBefore != 1 || onlineAfter != 1 {
		t.Fatalf("改名前后在线数应都是 1，得 %d → %d", onlineBefore, onlineAfter)
	}
	if before[0].Name != "旧名" || after[0].Name != "新名" {
		t.Fatalf("托盘显示名应取 ListDevices 的最新名字：改前 %q 改后 %q", before[0].Name, after[0].Name)
	}
	if before[0].ID != "ba0f" || after[0].ID != "ba0f" {
		t.Fatalf("改名后设备 ID 不能变：%q → %q", before[0].ID, after[0].ID)
	}
	if before[0].Online != after[0].Online {
		t.Fatalf("改名不应影响在线态：%+v → %+v", before[0], after[0])
	}
}

// 发现层这次没看到这台设备时（ListDevices 里没有它），托盘仍用 peers.json 的
// 名字兜底（显示与在线判定都按 ID，不依赖名字）。
func TestTrayDeviceStateFallsBackToPeerName(t *testing.T) {
	devs, online := trayDeviceState(nil, []pair.Peer{{ID: "ba0f", Name: "旧名"}}, nil)
	if len(devs) != 1 || devs[0].Name != "旧名" || online != 0 {
		t.Fatalf("ListDevices 没这台时应退回 peers.json 的名字且离线：online=%d devs=%+v", online, devs)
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

// 指纹要覆盖可变模型部分（共享目录 / 截图目录 / 剪贴板可用 / 控制模式与错误文本），
// 作为「漏通知」时的兜底；顺序变化不算变化。
func TestTrayModelKeyCoversMutableModel(t *testing.T) {
	base := tray.Model{
		OnlineCount:      1,
		Devices:          []tray.Device{{ID: "a", Name: "DESKTOP", Online: true}},
		SharedDirs:       []string{"/work", "/docs"},
		ScreenshotDir:    "/shots",
		ClipboardEnabled: true,
		ControlModes:     map[string]string{"a": "键盘控制"},
		ControlError:     "",
	}
	cases := []struct {
		name string
		mut  func(*tray.Model)
	}{
		{"共享目录增一条", func(m *tray.Model) { m.SharedDirs = append(m.SharedDirs, "/new") }},
		{"共享目录路径改掉", func(m *tray.Model) { m.SharedDirs = []string{"/docs", "/work2"} }},
		{"截图目录变了", func(m *tray.Model) { m.ScreenshotDir = "/shots2" }},
		{"剪贴板开关变了", func(m *tray.Model) { m.ClipboardEnabled = false }},
		{"控制模式变了", func(m *tray.Model) { m.ControlModes = map[string]string{"a": "鼠标控制"} }},
		{"控制模式多一台", func(m *tray.Model) {
			m.ControlModes = map[string]string{"a": "键盘控制", "b": "鼠标控制"}
		}},
		{"控制错误文本变了", func(m *tray.Model) { m.ControlError = "没有权限" }},
	}
	baseKey := trayModelKey(base)
	for _, c := range cases {
		m := base
		m.ControlModes = map[string]string{}
		for k, v := range base.ControlModes {
			m.ControlModes[k] = v
		}
		m.SharedDirs = append([]string(nil), base.SharedDirs...)
		c.mut(&m)
		if trayModelKey(m) == baseKey {
			t.Errorf("%s：指纹应变化，否则周期刷新不会重画菜单", c.name)
		}
	}

	// 顺序不同、内容相同：指纹必须一样（免得无故重建菜单）。
	reordered := base
	reordered.SharedDirs = []string{"/docs", "/work"}
	if trayModelKey(reordered) != baseKey {
		t.Fatal("共享目录顺序变了但内容相同，指纹应相同")
	}
}
