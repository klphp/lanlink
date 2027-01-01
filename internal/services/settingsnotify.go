package services

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
)

// settingsNotifyDebounce 本机配置变更后向各已配对设备发 settings.changed 的合并窗口：
// 同一设备在窗口内的多次变更只发一条（窗口从第一次变更起算，不续期）。
const settingsNotifyDebounce = 1500 * time.Millisecond

// settingsNotifierState 服务级通知器状态（懒建：测试里会有零值 LanlinkService）。
//
// 发通知不能进 settings.Store / shared.Store 的 onChange 回调同步调 pair.Call：
// 那会卡住写盘路径，最坏再等一个 remoteSettingsTimeout。所以这里只排定时器，
// 真正的 pair.Call 在 AfterFunc 的 goroutine 里跑。
type settingsNotifierState struct {
	mu     sync.Mutex
	delay  time.Duration          // 合并窗口（0 = 用 settingsNotifyDebounce）
	send   func(pair.Peer) error  // 发送实现（nil = 用服务自己的 sendSettingsChanged）
	timers map[string]*time.Timer // 每台设备一个待发定时器
}

// schedule 给每台设备排一个待发通知；同设备已有待发就合并掉。
func (st *settingsNotifierState) schedule(peers []pair.Peer, defSend func(pair.Peer) error) {
	if len(peers) == 0 {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.timers == nil {
		st.timers = make(map[string]*time.Timer)
	}
	delay := st.delay
	if delay <= 0 {
		delay = settingsNotifyDebounce
	}
	for _, p := range peers {
		if p.ID == "" || p.Addr == "" {
			continue
		}
		if _, ok := st.timers[p.ID]; ok {
			continue // 窗口内已有待发：合并
		}
		peer := p
		st.timers[peer.ID] = time.AfterFunc(delay, func() {
			st.mu.Lock()
			delete(st.timers, peer.ID)
			sender := st.send
			st.mu.Unlock()
			if sender == nil {
				sender = defSend
			}
			if sender == nil {
				return
			}
			if err := sender(peer); err != nil {
				slog.Warn("通知对方设置已变失败（对方界面可能未及时刷新）", "device", peer.ID, "err", err)
			}
		})
	}
}

// pending 当前还有几台设备在等发（测试用）。
func (st *settingsNotifierState) pending() int {
	st.mu.Lock()
	defer st.mu.Unlock()
	return len(st.timers)
}

// override 覆盖合并窗口与发送实现（测试用；使用前先调，别和 schedule 并发）。
func (st *settingsNotifierState) override(delay time.Duration, send func(pair.Peer) error) {
	st.mu.Lock()
	defer st.mu.Unlock()
	st.delay = delay
	st.send = send
}

// NotifyPairedPeersSettingsChanged 本机设置 / 共享目录变了，通知每台已配对设备
// 「变了，去重拉一遍」（可信通道 settings.changed，只带本机设备 ID，不带字段）。
//
// 只排去抖定时器，立即返回；发送在后台 goroutine，失败只记 warn。
func (s *LanlinkService) NotifyPairedPeersSettingsChanged() {
	if s == nil || s.peers == nil || s.ident == nil {
		return
	}
	s.peerNotify.schedule(s.peers.List(), s.sendSettingsChanged)
}

// sendSettingsChanged 给一台设备发 settings.changed（阻塞到对端应答或超时）。
func (s *LanlinkService) sendSettingsChanged(peer pair.Peer) error {
	if s == nil || s.ident == nil {
		return nil
	}
	body, err := json.Marshal(map[string]string{"id": s.ident.ID})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSettingsTimeout)
	defer cancel()
	_, err = pair.Call(ctx, peer.Addr, s.ident, peer, pair.Request{Op: settings.OpChanged, Body: body})
	return err
}
