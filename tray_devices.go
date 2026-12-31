package main

import (
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/tray"
)

// trayOnlineRefreshInterval 托盘菜单周期刷新间隔。
//
// 直连存活探测的结果不会主动通知托盘（探测成功只写进 pair.Liveness 的在线表），
// 所以托盘得定时重画一次菜单，把兜底探测到的在线状态带出来。
const trayOnlineRefreshInterval = 5 * time.Second

// trayDeviceState 把 ListDevices() 的结论套到已配对设备表上，得到托盘要的设备表与在线数。
//
// 在线判定只认 ListDevices() 的 Device.Online（它已经合并了「发现层在线」与
// 「直连存活探测通过」）——托盘不另外读发现层的 Peer.Online，否则 mDNS 收不到
// 应答时会与设置页 / MCP 得出两套结论。
//
// 显示名与 ListDevices() 同源：有发现层条目时取它报上来的最新名字（对方改名后
// 这里立刻跟着变），发现层没看到时退回 peers.json 里的名字。
//
// 每台设备都带 ID：托盘回调按 ID 命中设备，改名不影响点击。displays 也按 ID 索引。
//
// 设备顺序仍按 peers.json 的已配对表（与改前一致），不跟着 ListDevices 的排序走。
func trayDeviceState(devices []services.Device, peers []pair.Peer, displays map[string][]tray.Display) ([]tray.Device, int) {
	onlineByID := make(map[string]bool, len(devices))
	nameByID := make(map[string]string, len(devices))
	for _, d := range devices {
		if d.Online {
			onlineByID[d.ID] = true
		}
		if d.Name != "" {
			nameByID[d.ID] = d.Name
		}
	}
	devs := make([]tray.Device, 0, len(peers))
	online := 0
	for _, p := range peers {
		on := onlineByID[p.ID]
		if on {
			online++
		}
		name := nameByID[p.ID]
		if name == "" {
			name = p.Name
		}
		devs = append(devs, tray.Device{ID: p.ID, Name: name, Online: on, Displays: displays[p.ID]})
	}
	return devs, online
}

// trayModelKey 给托盘模型算一个比对的指纹：只包含在线/名字相关的那几项
// （状态行在线数 + 每台设备的在线态与显示名）。周期刷新拿它跟上一轮比，变了才重画菜单。
//
// 不把共享目录 / 控制模式等算进来：那些变了各自有回调即时刷新，混进来只会让
// 定时器无故重建菜单。
func trayModelKey(m tray.Model) string {
	b := make([]byte, 0, 16+len(m.Devices)*8)
	b = append(b, byte(m.OnlineCount), byte(m.OnlineCount>>8))
	for _, d := range m.Devices {
		b = append(b, byte(len(d.ID)), byte(len(d.ID)>>8))
		b = append(b, d.ID...)
		b = append(b, byte(len(d.Name)), byte(len(d.Name)>>8))
		b = append(b, d.Name...)
		if d.Online {
			b = append(b, 1)
		} else {
			b = append(b, 0)
		}
	}
	return string(b)
}
