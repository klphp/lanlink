package services

import (
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// EventRemoteSettingsTarget 托盘点了「远程设置」里的某台设备时发给设置窗口的事件。
//
// 前端订阅：Events.On(EventRemoteSettingsTarget, ...) 收到后调
// RemoteSettingsTarget() 取目标设备 ID 并切到那台设备的设置页。
// 用事件而不是窗口 URL 参数：设置窗口已打开时改 URL 不会重载页面；
// 还没打开时则由 mount 时调 RemoteSettingsTarget() 取到同一个值。
const EventRemoteSettingsTarget = "lanlink:remote-settings"

// remoteTargetState 待消费的远程设置目标设备（托盘写入，前端读取并消费）。
type remoteTargetState struct {
	mu  sync.Mutex
	id  string
	app *application.App
}

// AttachApp 绑上 app 实例（发事件用）。main 在 application.New 之后调用。
func (s *LanlinkService) AttachApp(app *application.App) {
	if s == nil {
		return
	}
	s.remoteTarget.mu.Lock()
	s.remoteTarget.app = app
	s.remoteTarget.mu.Unlock()
}

// SetRemoteSettingsTarget 记下要改哪台设备的设置，并通知设置窗口切换。
//
// 不管设置窗口是否已打开都先写 pending：窗口没开时前端 mount 后会调
// RemoteSettingsTarget() 取走；窗口已开时前端收到事件也会来取（同一个值，
// 取一个清一个，不会留下过期目标）。
func (s *LanlinkService) SetRemoteSettingsTarget(node string) {
	if s == nil {
		return
	}
	id := strings.TrimSpace(node)
	st := &s.remoteTarget
	st.mu.Lock()
	st.id = id
	app := st.app
	st.mu.Unlock()
	if app != nil && app.Event != nil {
		app.Event.Emit(EventRemoteSettingsTarget, id)
	}
}

// RemoteSettingsTarget 取走（读后清空）托盘指定的远程设置目标设备 ID；没有则空串。
//
// 前端约定：设置页 mount 时调一次，以及收到 EventRemoteSettingsTarget 时再调一次。
func (s *LanlinkService) RemoteSettingsTarget() string {
	if s == nil {
		return ""
	}
	st := &s.remoteTarget
	st.mu.Lock()
	defer st.mu.Unlock()
	id := st.id
	st.id = ""
	return id
}
