// Package input 把远程键鼠事件注入到本机（鼠标移动 / 点击 / 滚轮 / 键盘 / 文本）。
//
// # 选型
//
// 注入用 github.com/go-vgo/robotgo（Go 里成熟的全平台输入封装）。macOS 走
// 它的 cgo 实现（CGEvent），与本项目 internal/uiapi、internal/screenshot 同一套
// 构建方式；Windows 走它的纯 Go 子包 github.com/go-vgo/robotgo/win（SendInput，
// 无 cgo，可交叉编译）；其它平台返回 err.input.unsupported。
//
// # 权限
//
// macOS 注入事件需要「辅助功能」授权（AXIsProcessTrusted）。未授权时一律返回
// err.input.permissionDenied 加指引，绝不静默不动却报成功。Windows 走 SendInput，
// 没有系统级授权概念，Permission 恒为 true。
//
// # 边界
//
// 这里只管「注入」，不做本机键鼠捕获（监听），也不做屏幕坐标换算：坐标是注入
// 目标机的屏幕像素坐标，由调用方（远程截屏 / 界面）负责换算。
package input

import (
	"errors"
	"fmt"
	"log/slog"
)

// 错误码统一 err.<域>.<名>。
var (
	// ErrPermissionDenied 缺少「辅助功能」授权（或系统拒绝注入）。
	ErrPermissionDenied = errors.New("err.input.permissionDenied")
	// ErrLocalPermission 本机缺「辅助功能」授权（本地截图/注入后端没权限）。
	// 它是 ErrPermissionDenied 的子类：errors.Is(err, ErrPermissionDenied) 仍
	// 成立（既有判定不变），而 errors.Is(err, ErrLocalPermission) 只在「本机
	// 缺授权」时为真 —— 对方设备操作权限为禁止用的也是 ErrPermissionDenied，
	// 但那不该被当成需要去开本机系统设置。
	ErrLocalPermission = fmt.Errorf("%w", ErrPermissionDenied)
	// ErrUnsupported 当前平台不支持注入。
	ErrUnsupported = errors.New("err.input.unsupported")
	// ErrInvalidArgument 事件参数不合法（类型不认识、缺字段）。
	ErrInvalidArgument = errors.New("err.input.invalidArgument")
	// ErrInjectFailed 系统调用注入失败。
	ErrInjectFailed = errors.New("err.input.injectFailed")
	// ErrStopped 本机用户点了「停止控制」，暂停接受远程注入。
	ErrStopped = errors.New("err.input.stopped")
	// ErrSessionUnsupported 旧版本对端不认控制会话信令（unknown op）。
	// 只是提示：浮窗退回空闲规则，不影响注入。
	ErrSessionUnsupported = errors.New("err.input.sessionUnsupported")
)

// PermissionHint 辅助功能未授权时的指引（照抄到错误文案里）。
const PermissionHint = "请到 系统设置 → 隐私与安全性 → 辅助功能 里勾选 LanLink，然后重新启动应用"

// 事件类型（Event.Type 的取值）。参数用明确字段，不用巨型 map。
const (
	// EventMove 相对移动：DX / DY。
	EventMove = "move"
	// EventMoveTo 绝对定位：X / Y（屏幕像素）。
	EventMoveTo = "moveTo"
	// EventMouseDown 左键按下。
	EventMouseDown = "mouseDown"
	// EventMouseUp 左键抬起。
	EventMouseUp = "mouseUp"
	// EventClick 左键单击。
	EventClick = "click"
	// EventRightClick 右键单击。
	EventRightClick = "rightClick"
	// EventScroll 滚轮：DX 横向、DY 纵向（按 robotgo 约定：正数向上 / 向左）。
	EventScroll = "scroll"
	// EventKeyDown 键盘按下：Key（robotgo 键名，如 "a"、"enter"、"cmd"）。
	EventKeyDown = "keyDown"
	// EventKeyUp 键盘抬起：Key。
	EventKeyUp = "keyUp"
	// EventType 输入一段文本：Text。
	EventType = "type"
)

// Event 一条键鼠事件。
type Event struct {
	Type string `json:"type"`
	X    int    `json:"x,omitempty"`
	Y    int    `json:"y,omitempty"`
	DX   int    `json:"dx,omitempty"`
	DY   int    `json:"dy,omitempty"`
	Key  string `json:"key,omitempty"`
	Text string `json:"text,omitempty"`
}

// Validate 校验事件本身是否合法（不看权限）。
func (ev Event) Validate() error {
	switch ev.Type {
	case EventMove, EventScroll, EventMoveTo,
		EventMouseDown, EventMouseUp, EventClick, EventRightClick:
		return nil
	case EventKeyDown, EventKeyUp:
		if ev.Key == "" {
			return fmt.Errorf("%w：%s 缺 key", ErrInvalidArgument, ev.Type)
		}
		return nil
	case EventType:
		if ev.Text == "" {
			return fmt.Errorf("%w：type 缺 text", ErrInvalidArgument)
		}
		return nil
	case "":
		return fmt.Errorf("%w：缺 type", ErrInvalidArgument)
	default:
		return fmt.Errorf("%w：不认识的事件类型 %q", ErrInvalidArgument, ev.Type)
	}
}

// Backend 平台注入实现（单测注入假实现，不真发系统事件）。
type Backend interface {
	// Permission 是否已获「辅助功能」授权（Windows 恒为 true）。
	Permission() (bool, error)
	// MoveTo 把鼠标移到屏幕绝对坐标 (x, y)。
	MoveTo(x, y int) error
	// MoveBy 相对移动 (dx, dy)。
	MoveBy(dx, dy int) error
	// MouseDown / MouseUp 左键按下 / 抬起。
	MouseDown() error
	MouseUp() error
	// Click 左键单击。
	Click() error
	// RightClick 右键单击。
	RightClick() error
	// Scroll 滚轮：dx 横向、dy 纵向。
	Scroll(dx, dy int) error
	// KeyDown / KeyUp 键盘按下 / 抬起（键名同 robotgo）。
	KeyDown(key string) error
	KeyUp(key string) error
	// TypeText 输入一段文本。
	TypeText(text string) error
}

// Options 构造参数。
type Options struct {
	// Backend 平台实现；nil = 用当前平台的真实实现。
	Backend Backend
	Logger  *slog.Logger
	// Control 受控态机（本机收到远程键鼠事件时用）；nil = 不做暂停/超时判定。
	Control *Control
}

// Service 键鼠注入服务。
type Service struct {
	be      Backend
	log     *slog.Logger
	control *Control
}

// New 构造注入服务。
func New(opts Options) *Service {
	be := opts.Backend
	if be == nil {
		be = platformBackend()
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{be: be, log: log, control: opts.Control}
}

// sessionStart 控制方声明开始控制（受控态机进入控制会话）。
func (s *Service) sessionStart() {
	if s == nil || s.control == nil {
		return
	}
	s.control.SessionStart()
}

// sessionStop 控制方声明停止控制（受控态机结束控制会话）。
func (s *Service) sessionStop() {
	if s == nil || s.control == nil {
		return
	}
	s.control.SessionStop()
}

// allowRemote 远程注入前的受控态判定（nil 控制机 = 放行）。
func (s *Service) allowRemote() error {
	if s == nil || s.control == nil {
		return nil
	}
	return s.control.Allow()
}

// Permission 当前是否已获「辅助功能」授权。
func (s *Service) Permission() (bool, error) {
	if s == nil || s.be == nil {
		return false, fmt.Errorf("%w：注入后端不可用", ErrUnsupported)
	}
	return s.be.Permission()
}

// Inject 注入一条事件。
//
// 未授权时返回 err.input.permissionDenied 并附指引；参数不合法返回
// err.input.invalidArgument —— 都不会静默返回成功。
func (s *Service) Inject(ev Event) error {
	if s == nil || s.be == nil {
		return fmt.Errorf("%w：注入后端不可用", ErrUnsupported)
	}
	if err := ev.Validate(); err != nil {
		return err
	}
	ok, err := s.be.Permission()
	if err != nil {
		return fmt.Errorf("%w：%v", ErrInjectFailed, err)
	}
	if !ok {
		return fmt.Errorf("%w：%s", ErrLocalPermission, PermissionHint)
	}
	switch ev.Type {
	case EventMove:
		err = s.be.MoveBy(ev.DX, ev.DY)
	case EventMoveTo:
		err = s.be.MoveTo(ev.X, ev.Y)
	case EventMouseDown:
		err = s.be.MouseDown()
	case EventMouseUp:
		err = s.be.MouseUp()
	case EventClick:
		err = s.be.Click()
	case EventRightClick:
		err = s.be.RightClick()
	case EventScroll:
		err = s.be.Scroll(ev.DX, ev.DY)
	case EventKeyDown:
		err = s.be.KeyDown(ev.Key)
	case EventKeyUp:
		err = s.be.KeyUp(ev.Key)
	case EventType:
		err = s.be.TypeText(ev.Text)
	default:
		return fmt.Errorf("%w：不认识的事件类型 %q", ErrInvalidArgument, ev.Type)
	}
	if err != nil {
		return fmt.Errorf("%w：%s 失败：%v", ErrInjectFailed, ev.Type, err)
	}
	return nil
}
