package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
)

// ControlState 本机键鼠控制态（托盘 / 前端读取）。
type ControlState struct {
	Active    bool   `json:"active"`
	DeviceID  string `json:"deviceId,omitempty"`
	Mode      string `json:"mode,omitempty"`
	LastError string `json:"lastError,omitempty"`
	// LocalPermission 这次失败是不是「本机缺辅助功能授权」（errors.Is(err,
	// input.ErrLocalPermission)）。托盘靠它决定原因行能不能点；不能拿错误
	// 文案去匹配 —— 对方设备缺授权时文案里也有 PermissionHint，但那不是本机
	// 缺授权。
	LocalPermission bool `json:"localPermission,omitempty"`
}

// recordRunErr 记录采集协程的结束错误。
//
// LocalPermission 只认 errors.Is(err, input.ErrLocalPermission)，不看错误文案：
// 对方设备缺「辅助功能」授权时返回的文案里也带 PermissionHint，但那不是本机
// 缺授权，托盘原因行不该变成可点。
func (st *ControlState) recordRunErr(err error) {
	if err == nil {
		return
	}
	st.LastError = err.Error()
	st.LocalPermission = errors.Is(err, input.ErrLocalPermission)
}

// controlState 控制态 + 取消函数（同一时刻只控制一台设备）。
type controlState struct {
	mu     sync.Mutex
	cancel context.CancelFunc
	state  ControlState
	// gen 每次 StartControl / StopControl 自增；采集 goroutine 退出时只在
	// 自己的代次仍是最新时才改状态，避免切设备时旧协程把新状态清掉。
	gen int
	// sampler 键鼠采样器（nil = 当前平台实现）；测试注入用。
	sampler input.Sampler
	// onEnd 采集协程自己退出（连续发送失败 / 采样器报错）时的回调，main 注入用来刷托盘。
	// 主动 StopControl 不调用它（见 StartControl 里的注释），免得把用户停止报成失败。
	onEnd func(ControlState)
	// session 当前控制会话 id（每次 StartControl 换一个）；StopControl / 采集退出
	// 时用它发 input.session.stop。空 = 没有进行中的控制。
	session string
	// peer 当前在控制的对方设备（结束会话时用它发信令）。
	peer pair.Peer
	// sessionSeq 会话 id 的自增计数（只在本机内存里用来区分会话）。
	sessionSeq int
}

// controlSessionTimeout 控制会话信令（input.session.start / stop）的发送超时。
//
// 信令只是让对方的「停止控制」浮窗按会话开关，发不出去也不该拖住控制本身，
// 所以给一个短超时、失败只记 warn。
const controlSessionTimeout = 3 * time.Second

// sendControlSession 发一条控制会话信令（start=true 开始，false 结束）。
//
// 旧版本对端不认这两个 op（回 unknown op）：Debug 一行就行，不算异常 ——
// 对方退回自己的空闲规则。其它错误记 warn，一律不往上抛。
func (s *LanlinkService) sendControlSession(peer pair.Peer, sessionID string, start bool) {
	if s == nil || s.inject == nil || strings.TrimSpace(sessionID) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), controlSessionTimeout)
	defer cancel()
	act := "开始"
	if !start {
		act = "结束"
	}
	if err := s.inject.SendSession(ctx, peer, sessionID, start); err != nil {
		if errors.Is(err, input.ErrSessionUnsupported) {
			slog.Debug("对方不认识控制会话信令（旧版本），退回空闲规则", "device", peer.Name, "action", act)
			return
		}
		slog.Warn("发送控制会话信令失败", "device", peer.Name, "action", act, "err", err)
	}
}

// StartControl 开始控制 deviceID：采集本机键鼠并发 input.event。
//
// mode 取托盘文案（键盘控制 / 鼠标控制 / 键鼠控制）或 keyboard / mouse / both。
// 未配对返回 err.pair.notPaired；本机没有「辅助功能」授权时返回
// err.input.permissionDenied 加指引（不静默什么都不发）。
func (s *LanlinkService) StartControl(deviceID string, mode string) error {
	if s == nil || s.inject == nil || s.peers == nil {
		return ErrUnavailable
	}
	id := strings.TrimSpace(deviceID)
	peer, ok := s.peers.Get(id)
	if !ok {
		return fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	m, err := input.ParseControlMode(mode)
	if err != nil {
		return err
	}
	cap := input.NewCapture(s.ctl.sampler, m, slog.Default())
	okPerm, perr := cap.Permission()
	if perr != nil {
		// 采集后端不可用（ErrUnsupported 等）：原样透传，别包成 ErrLocalPermission，
		// 否则「平台不支持」会被当成「缺辅助功能授权」去弹系统设置。
		return perr
	}
	if !okPerm {
		return fmt.Errorf("%w：%s", input.ErrLocalPermission, input.PermissionHint)
	}

	ctx, cancel := context.WithCancel(context.Background())

	// 一次持锁完成「取旧 cancel + gen++ + 写新 cancel/state」：不留缝隙，
	// 并发的 StopControl 不会落在两段锁中间被吃掉（旧写法是两段锁）。
	s.ctl.mu.Lock()
	prev := s.ctl.cancel
	// 换设备时把上一台的控制会话结束掉，别让它的浮窗一直挂着。
	prevPeer := s.ctl.peer
	prevSession := s.ctl.session
	s.ctl.gen++
	gen := s.ctl.gen
	s.ctl.cancel = cancel
	s.ctl.peer = peer
	s.ctl.sessionSeq++
	sessionID := strconv.Itoa(s.ctl.sessionSeq)
	s.ctl.session = sessionID
	s.ctl.state = ControlState{Active: true, DeviceID: id, Mode: string(m)}
	s.ctl.mu.Unlock()
	if prev != nil {
		prev()
	}
	if prevSession != "" && prevPeer.ID != "" && prevPeer.ID != peer.ID {
		go s.sendControlSession(prevPeer, prevSession, false)
	}
	// 告诉对方「开始控制」：对方据此把「停止控制」浮窗按会话保持住
	// （旧版本对端不认这个 op，只记 debug，不影响注入）。
	go s.sendControlSession(peer, sessionID, true)

	go func() {
		fails := 0
		runErr := cap.Run(ctx, func(ev input.Event) error {
			if _, e := s.inject.Send(ctx, peer, []input.Event{ev}); e != nil {
				fails++
				if fails <= 3 {
					slog.Warn("发送键鼠事件失败", "device", peer.Name, "type", ev.Type, "err", e)
				}
				if fails >= 3 {
					return e
				}
				return nil
			}
			fails = 0
			return nil
		})
		s.ctl.mu.Lock()
		ended := false
		var endState ControlState
		onEnd := s.ctl.onEnd
		stopSession := ""
		if s.ctl.gen == gen {
			s.ctl.cancel = nil
			s.ctl.state.Active = false
			s.ctl.state.recordRunErr(runErr)
			stopSession = s.ctl.session
			s.ctl.session = ""
			s.ctl.peer = pair.Peer{}
			// 代次仍是自己 = 不是被 StopControl / 换设备顶掉的，是采集自己退出的。
			ended = true
			endState = s.ctl.state
		}
		s.ctl.mu.Unlock()
		if ended && stopSession != "" {
			// 采集自己退出也要告诉对方结束会话，否则对方浮窗会一直挂着。
			go s.sendControlSession(peer, stopSession, false)
		}
		if runErr != nil {
			slog.Warn("键鼠控制已中止", "device", peer.Name, "err", runErr)
		}
		// 锁外回调：main 用它清掉托盘上的勾并把 LastError 显示成原因行。
		// 必须锁外调，回调里会去拿 trayMu，跟自己这把锁不是同一把但仍要避免嵌套。
		if ended && onEnd != nil {
			onEnd(endState)
		}
	}()
	slog.Info("键鼠控制已开始", "device", peer.Name, "mode", string(m))
	return nil
}

// StopControl 停止本机的键鼠控制（没在控制时是空操作）。
func (s *LanlinkService) StopControl() {
	if s == nil {
		return
	}
	s.ctl.mu.Lock()
	cancel := s.ctl.cancel
	was := s.ctl.state.Active
	stopPeer := s.ctl.peer
	stopSession := s.ctl.session
	s.ctl.cancel = nil
	s.ctl.gen++
	s.ctl.state = ControlState{}
	s.ctl.session = ""
	s.ctl.peer = pair.Peer{}
	s.ctl.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if stopSession != "" && stopPeer.ID != "" {
		// 对方浮窗按会话保持：结束会话的信令要发出去（异步，失败只记 warn，
		// 不拖住本机的停止动作）。
		go s.sendControlSession(stopPeer, stopSession, false)
	}
	if was {
		slog.Info("键鼠控制已停止")
	}
}

// OnControlEnd 挂上「控制自己中止」的回调（main 用它刷新托盘）。
//
// 口径：只有采集协程自己退出（连续发送失败、采样器报错）才回调；
// 用户点「关闭」或切设备走 StopControl/StartControl，代次已变，不回调 ——
// 那种情况托盘本来就自己刷了，而且不能把用户主动停止显示成一次失败。
func (s *LanlinkService) OnControlEnd(fn func(ControlState)) {
	if s == nil {
		return
	}
	s.ctl.mu.Lock()
	s.ctl.onEnd = fn
	s.ctl.mu.Unlock()
}

// ControlState 当前控制态快照。
func (s *LanlinkService) ControlState() ControlState {
	if s == nil {
		return ControlState{}
	}
	s.ctl.mu.Lock()
	defer s.ctl.mu.Unlock()
	return s.ctl.state
}
