package main

import (
	"log/slog"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/shared"
	"github.com/klphp/lanlink/internal/tray"
)

// trayRemoteSharedBackoff 拉某台设备共享目录失败后的退避窗口。
//
// 拉取放在 5 秒周期刷新里异步做：失败（对方离线、操作权限禁止、超时）只记
// 一条 Warn，然后 30 秒内不再重试同一台，免得每 5 秒刷一行日志。
const trayRemoteSharedBackoff = 30 * time.Second

// trayRemoteShared 托盘「共享目录」三级菜单的目录缓存：设备 ID → 该设备的共享目录。
//
// 三层结构：共享目录 ▸ 设备 ▸ 该设备的共享目录。第三层的数据要跨机拉（走
// LanlinkService.RemoteSharedDirs），不能阻塞菜单构建，所以由周期刷新异步拉、
// 成功写缓存并触发重画。缓存里没有某台设备 = 还没拉到（菜单项显示「读取中」），
// 缓存里是空切片 = 拉到了但对方没共享任何目录（显示「（未共享目录）」）。
type trayRemoteShared struct {
	mu       sync.Mutex
	entries  map[string][]tray.RemoteSharedEntry
	failAt   map[string]time.Time
	inflight map[string]bool
	// now 取当前时间（测试注入）。
	now func() time.Time
}

func newTrayRemoteShared() *trayRemoteShared {
	return &trayRemoteShared{
		entries:  map[string][]tray.RemoteSharedEntry{},
		failAt:   map[string]time.Time{},
		inflight: map[string]bool{},
		now:      time.Now,
	}
}

// snapshot 给托盘模型用的缓存副本（设备 ID → 目录列表）。
func (c *trayRemoteShared) snapshot() map[string][]tray.RemoteSharedEntry {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) == 0 {
		return nil
	}
	out := make(map[string][]tray.RemoteSharedEntry, len(c.entries))
	for id, ents := range c.entries {
		cp := make([]tray.RemoteSharedEntry, len(ents))
		copy(cp, ents)
		out[id] = cp
	}
	return out
}

// refresh 在周期刷新里调用：清掉离线设备的缓存，对「在线且缓存里没有」的设备
// 异步拉一次共享目录列表（不阻塞调用方）。fetch 在 goroutine 里跑，成功后写缓存
// 并触发 notify；失败记一条 Warn 并进入 30 秒退避。
func (c *trayRemoteShared) refresh(devices []services.Device, peers []pair.Peer, fetch func(id string) ([]shared.Entry, error), notify func()) {
	online := make(map[string]bool, len(devices))
	for _, d := range devices {
		if d.Online && d.Paired {
			online[d.ID] = true
		}
	}
	paired := make(map[string]bool, len(peers))
	for _, p := range peers {
		paired[p.ID] = true
	}

	c.mu.Lock()
	// 离线或已不在已配对列表里的设备：清掉缓存与退避（下次上线重新拉）。
	for id := range c.entries {
		if !online[id] || !paired[id] {
			delete(c.entries, id)
			delete(c.failAt, id)
		}
	}
	for id := range c.failAt {
		if !online[id] || !paired[id] {
			delete(c.failAt, id)
		}
	}
	now := c.now()
	var todo []string
	for _, p := range peers {
		id := p.ID
		if !online[id] || !paired[id] {
			continue
		}
		if _, ok := c.entries[id]; ok {
			continue
		}
		if c.inflight[id] {
			continue
		}
		if at, ok := c.failAt[id]; ok && now.Sub(at) < trayRemoteSharedBackoff {
			continue
		}
		c.inflight[id] = true
		todo = append(todo, id)
	}
	c.mu.Unlock()

	for _, id := range todo {
		devID := id
		go func() {
			ents, err := fetch(devID)
			c.mu.Lock()
			delete(c.inflight, devID)
			if err != nil {
				c.failAt[devID] = c.now()
				c.mu.Unlock()
				// 失败只记一次，退避窗口内不再重试，避免每 5 秒刷日志。
				slog.Warn("托盘读取对方共享目录失败", "device", devID, "err", err)
				return
			}
			out := make([]tray.RemoteSharedEntry, 0, len(ents))
			for _, e := range ents {
				out = append(out, tray.RemoteSharedEntry{Path: e.Path, Access: e.Access})
			}
			c.entries[devID] = out
			delete(c.failAt, devID)
			c.mu.Unlock()
			if notify != nil {
				notify()
			}
		}()
	}
}
