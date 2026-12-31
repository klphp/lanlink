package services

import "github.com/klphp/lanlink/internal/input"

// InputControlService 受控端「停止控制」浮窗的 Go 绑定（只两个方法）。
//
// 浮窗只做两件事：点按钮 → 立刻进入暂停态并隐藏；显示时查一下当前状态。
// 受控态全部在 internal/input 的 Control 里（内存态，不写 settings.json、
// 不改用户的操作权限）。
type InputControlService struct {
	ctl *input.Control
}

// NewInputControlService 构造绑定服务。ctl 为 nil 时两个方法都是安全的空操作
// （托盘常驻但配对通道没起来时就走这条，浮窗也不会出现）。
func NewInputControlService(ctl *input.Control) *InputControlService {
	return &InputControlService{ctl: ctl}
}

// StopInputControl 用户点了「停止控制」：进入暂停态（后续 input.event 一律
// 拒绝，返回 err.input.stopped），并立刻关闭浮窗。返回是否确实进入了暂停态。
func (s *InputControlService) StopInputControl() bool {
	if s == nil || s.ctl == nil {
		return false
	}
	return s.ctl.Stop()
}

// InputControlState 当前受控态快照（active 3 秒内有事件，stopped 已点停止）。
func (s *InputControlService) InputControlState() input.ControlState {
	if s == nil || s.ctl == nil {
		return input.ControlState{}
	}
	return s.ctl.State()
}
