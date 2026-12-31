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
	mu  sync.Mutex
	id  string
	dir string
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
	st.dir = ""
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
	st.dir = ""
	return id
}

// SetRemoteSharedTargetDir 记下「哪台设备的哪个共享目录」并通知窗口切换。
//
// 与 SetRemoteSharedTarget 同一份待消费状态（事件也同一个），只是多带一个
// 目录路径：前端取到后除了打开那台设备的共享目录面板，还可定位到这一条。
// dir 为空时等价于 SetRemoteSharedTarget(node)（只到设备面板）。
func (s *LanlinkService) SetRemoteSharedTargetDir(node, dir string) {
	if s == nil {
		return
	}
	id := strings.TrimSpace(node)
	st := &s.remoteShared
	st.mu.Lock()
	st.id = id
	st.dir = strings.TrimSpace(dir)
	st.mu.Unlock()

	s.remoteTarget.mu.Lock()
	app := s.remoteTarget.app
	s.remoteTarget.mu.Unlock()
	if app != nil && app.Event != nil {
		app.Event.Emit(EventRemoteSharedTarget, id)
	}
}

// RemoteSharedTargetDir 取走（读后清空）托盘指定的共享目录路径；没有则空串。
//
// 读后清空与 RemoteSharedTarget 一致：调用方先取 ID 再取目录（先取 ID 会把
// 两个都清掉），所以前端要一次性取全会用 RemoteSharedTargetWithDir。
func (s *LanlinkService) RemoteSharedTargetDir() string {
	if s == nil {
		return ""
	}
	st := &s.remoteShared
	st.mu.Lock()
	defer st.mu.Unlock()
	dir := st.dir
	st.dir = ""
	return dir
}

// RemoteSharedTargetWithDir 一次性取走（读后清空）目标设备 ID 与目录路径。
//
// 前端一次调用就能把两个值都拿到，避免「先取 ID 再取 dir」时 ID 已把 dir
// 清空的顺序坑。
func (s *LanlinkService) RemoteSharedTargetWithDir() (string, string) {
	if s == nil {
		return "", ""
	}
	st := &s.remoteShared
	st.mu.Lock()
	defer st.mu.Unlock()
	id, dir := st.id, st.dir
	st.id, st.dir = "", ""
	return id, dir
}
