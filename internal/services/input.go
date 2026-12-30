package services

import (
	"context"
	"fmt"
	"strings"

	"github.com/klphp/lanlink/internal/input"
)

// InputEvent 一条键鼠事件（前端 / 绑定的视图，字段与 input.Event 对应）。
//
// Type 取值：move（DX/DY 相对移动）、moveTo（X/Y 绝对定位）、mouseDown、
// mouseUp、click（左键）、rightClick、scroll（DX/DY）、keyDown / keyUp（Key）、
// type（Text）。
type InputEvent struct {
	Type string `json:"type"`
	X    int    `json:"x,omitempty"`
	Y    int    `json:"y,omitempty"`
	DX   int    `json:"dx,omitempty"`
	DY   int    `json:"dy,omitempty"`
	Key  string `json:"key,omitempty"`
	Text string `json:"text,omitempty"`
}

// AttachInput 挂上跨机键鼠注入发起方（main 构造后调用）。
func (s *LanlinkService) AttachInput(c *input.Client) {
	if s == nil {
		return
	}
	s.inject = c
}

// SendInputEvent 把一条键鼠事件发给 deviceID 那台设备（走可信通道 input.event）。
// 返回实际注入条数（1 条）。
//
// 对方操作权限为禁止时原样返回 err.input.permissionDenied（文案带对方设备名）；
// 对方未获辅助功能授权时原样返回 err.input.permissionDenied 加指引；
// 事件参数不合法返回 err.input.invalidArgument。
func (s *LanlinkService) SendInputEvent(deviceID string, ev InputEvent) (int, error) {
	if s == nil || s.inject == nil || s.peers == nil {
		return 0, ErrUnavailable
	}
	id := strings.TrimSpace(deviceID)
	peer, ok := s.peers.Get(id)
	if !ok {
		return 0, fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	n, err := s.inject.Send(context.Background(), peer, []input.Event{{
		Type: ev.Type,
		X:    ev.X,
		Y:    ev.Y,
		DX:   ev.DX,
		DY:   ev.DY,
		Key:  ev.Key,
		Text: ev.Text,
	}})
	if err != nil {
		// 原因原样带回：对方明确拒绝时错误里带 err.input.permissionDenied 与文案，
		// 参数不合法是 err.input.invalidArgument —— 都不改写错误码，方便前端识别。
		return n, err
	}
	return n, nil
}
