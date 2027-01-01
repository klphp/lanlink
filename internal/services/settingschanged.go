package services

// EventSettingsChanged 本机设置或共享目录被改（本机设置页 / 远程改 / 托盘）后
// 发给窗口的事件：前端收到后重拉自己的数据。
const EventSettingsChanged = "lanlink:settings-changed"

// EventRemoteSettingsChanged 某台已配对设备的设置变了（本机改它成功 / 它回执
// settings.changed 通知）时发给窗口的事件，payload 是那台设备的 ID。
// 远程设置面板收到后按 ID 重新调 RemoteGetSettings 拉一遍，不照搬任何传来的字段。
const EventRemoteSettingsChanged = "lanlink:remote-settings-changed"

// emitEvent 往已绑定的 app 发一个事件；app 尚未绑定（启动早期）时静默跳过。
func (s *LanlinkService) emitEvent(name string, payload any) {
	if s == nil {
		return
	}
	if hook := s.emitHook; hook != nil {
		hook(name, payload)
		return
	}
	s.remoteTarget.mu.Lock()
	app := s.remoteTarget.app
	s.remoteTarget.mu.Unlock()
	if app == nil || app.Event == nil {
		return
	}
	app.Event.Emit(name, payload)
}

// EmitSettingsChanged 本机设置变了，通知窗口重拉。
func (s *LanlinkService) EmitSettingsChanged() {
	s.emitEvent(EventSettingsChanged, nil)
}

// EmitRemoteSettingsChanged 某台设备的设置变了，通知窗口按设备 ID 重拉。
func (s *LanlinkService) EmitRemoteSettingsChanged(deviceID string) {
	if deviceID == "" {
		return
	}
	s.emitEvent(EventRemoteSettingsChanged, deviceID)
}
