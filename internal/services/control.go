package services

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/klphp/lanlink/internal/input"
)

// ControlState 本机键鼠控制态（托盘 / 前端读取）。
type ControlState struct {
	Active    bool   `json:"active"`
	DeviceID  string `json:"deviceId,omitempty"`
	Mode      string `json:"mode,omitempty"`
	LastError string `json:"lastError,omitempty"`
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
		return fmt.Errorf("%w：%v", input.ErrPermissionDenied, perr)
	}
	if !okPerm {
		return fmt.Errorf("%w：%s", input.ErrPermissionDenied, input.PermissionHint)
	}

	s.ctl.mu.Lock()
	prev := s.ctl.cancel
	s.ctl.cancel = nil
	s.ctl.gen++
	gen := s.ctl.gen
	s.ctl.mu.Unlock()
	if prev != nil {
		prev()
	}

	ctx, cancel := context.WithCancel(context.Background())
	s.ctl.mu.Lock()
	s.ctl.cancel = cancel
	s.ctl.state = ControlState{Active: true, DeviceID: id, Mode: string(m)}
	s.ctl.mu.Unlock()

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
		if s.ctl.gen == gen {
			s.ctl.cancel = nil
			s.ctl.state.Active = false
			if runErr != nil {
				s.ctl.state.LastError = runErr.Error()
			}
		}
		s.ctl.mu.Unlock()
		if runErr != nil {
			slog.Warn("键鼠控制已中止", "device", peer.Name, "err", runErr)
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
	s.ctl.cancel = nil
	s.ctl.gen++
	s.ctl.state = ControlState{}
	s.ctl.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if was {
		slog.Info("键鼠控制已停止")
	}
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
