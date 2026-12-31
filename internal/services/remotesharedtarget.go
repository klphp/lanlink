package services

import (
	"strings"
	"sync"
)

// EventRemoteSharedTarget 托盘点了对方组「共享目录」里的某台设备时发给窗口的事件。
//
// 前端订阅：Events.On(EventRemoteSharedTarget, ...) 收到后调
// RemoteSharedTarget() 取目标设备 ID，再去打开那台设备的共享目录面板。
// 口径与 EventRemoteSettingsTarget 一致：用事件而不是窗口 URL 参数，
// 窗口已打开时改 URL 不会重载页面；还没打开时则由 mount 时取同一个值。
const EventRemoteSharedTarget = "lanlink:remote-shared"

// remoteSharedTargetState 待消费的远程共享目录目标设备（托盘写入，前端读取并消费）。
//
// 只存 mu + id：app 实例已经在 remoteTarget 里挂过，发事件时复用
// s.remoteTarget.app（用 s.remoteTarget.mu 取），不再存第二份 app，
// 避免两处 AttachApp 状态不一致。
type remoteSharedTargetState struct {
	mu sync.Mutex
	id string
}

// SetRemoteSharedTarget 记下要打开哪台设备的共享目录面板，并通知窗口切换。
//
// 先写 pending：窗口没开时前端 mount 后会调 RemoteSharedTarget() 取走；
// 窗口已开时前端收到事件也会来取（同一个值，取一个清一个）。
func (s *LanlinkService) SetRemoteSharedTarget(node string) {
	if s == nil {
		return
	}
	id := strings.TrimSpace(node)
	st := &s.remoteShared
	st.mu.Lock()
	st.id = id
	st.mu.Unlock()

	// 事件发射复用 remoteTarget 上挂的 app 实例（同一份 AttachApp）。
	s.remoteTarget.mu.Lock()
	app := s.remoteTarget.app
	s.remoteTarget.mu.Unlock()
	if app != nil && app.Event != nil {
		app.Event.Emit(EventRemoteSharedTarget, id)
	}
}

// RemoteSharedTarget 取走（读后清空）托盘指定的远程共享目录目标设备 ID；没有则空串。
func (s *LanlinkService) RemoteSharedTarget() string {
	if s == nil {
		return ""
	}
	st := &s.remoteShared
	st.mu.Lock()
	defer st.mu.Unlock()
	id := st.id
	st.id = ""
	return id
}
