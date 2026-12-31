package services

import "sync"

// EventMountError 托盘点「共享目录 ▸ 设备 ▸ 目录」挂载失败（或本平台不支持）时
// 发给窗口的事件，payload 是 i18n 键串（`err.mount.failed|<detail>` 或裸键）。
//
// 为什么用事件而不是原生对话框：Go 侧不内置翻译表，原生对话框拿不到用户当前
// 界面语言，只能把键名原样摆出来。前端收到后用 formatError() 翻成句子再显示。
const EventMountError = "lanlink:mount-error"

// mountErrState 待显示的挂载提示。
//
// 存一份 pending：窗口一个都没开时事件没人收，main 会先打开设置窗口，
// 窗口挂载完调 TakeMountError() 取走这条，保证点得到的这一下一定有可见反馈。
type mountErrState struct {
	mu  sync.Mutex
	msg string
}

// EmitMountError 记下待显示的挂载提示并发事件通知窗口。
func (s *LanlinkService) EmitMountError(msg string) {
	if s == nil || msg == "" {
		return
	}
	st := &s.mountErr
	st.mu.Lock()
	st.msg = msg
	st.mu.Unlock()

	s.remoteTarget.mu.Lock()
	app := s.remoteTarget.app
	s.remoteTarget.mu.Unlock()
	if app != nil && app.Event != nil {
		app.Event.Emit(EventMountError, msg)
	}
}

// TakeMountError 取走（读后清空）待显示的挂载提示；没有则空串。
func (s *LanlinkService) TakeMountError() string {
	if s == nil {
		return ""
	}
	st := &s.mountErr
	st.mu.Lock()
	defer st.mu.Unlock()
	msg := st.msg
	st.msg = ""
	return msg
}
