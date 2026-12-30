package mcp

// 第五批：键鼠控制（input.event / input.permission）。
//
// 本机直接调 internal/input 的 Service.Inject / Permission；跨机复用已经注册在
// 配对通道上的 input.event 操作（internal/input 的 Client/Server），不另造注入协议：
// 被请求方按本机「操作权限」自动应答，禁止时回带设备名的拒绝。
// 缺「辅助功能」授权时 internal/input 回 err.input.permissionDenied 加指引，这里原样透传，
// 绝不当成功返回。

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/input"
)

// 第五批的工具名。
const (
	ToolInputEvent      = "input.event"
	ToolInputPermission = "input.permission"
)

// OpInputPerm 跨机的「辅助功能授权状态」查询：被请求方在配对通道上注册，
// 按本机操作权限自动应答。input.event 走 internal/input 自己的 OpEvent，不重复注册。
const OpInputPerm = "mcp.inputperm"

// ── input.event ─────────────────────────────────────────────────

// InputEventIn input.event 的入参：按 type 取用对应字段。
//
// type 取值（与 internal/input 的 Event.Type 一致）：
//
//	move（DX/DY）、moveTo（X/Y）、mouseDown、mouseUp、click、rightClick、
//	scroll（DX/DY）、keyDown / keyUp（Key）、type（Text）。
type InputEventIn struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Type string `json:"type" jsonschema:"事件类型：move / moveTo / mouseDown / mouseUp / click / rightClick / scroll / keyDown / keyUp / type"`
	X    int    `json:"x,omitempty" jsonschema:"绝对坐标 X（事件类型 moveTo 时用，单位是目标机屏幕像素）"`
	Y    int    `json:"y,omitempty" jsonschema:"绝对坐标 Y（事件类型 moveTo 时用）"`
	DX   int    `json:"dx,omitempty" jsonschema:"横向位移（move 相对移动 / scroll 横向滚动）"`
	DY   int    `json:"dy,omitempty" jsonschema:"纵向位移（move 相对移动 / scroll 纵向滚动）"`
	Key  string `json:"key,omitempty" jsonschema:"键名（keyDown 或 keyUp 时必填，如 a、enter、cmd）"`
	Text string `json:"text,omitempty" jsonschema:"要输入的文本（事件类型为 type 时必填）"`
}

// InputEventOut input.event 的返回：host / at 用于多机时间线对齐；Applied 是实际注入条数（1）。
type InputEventOut struct {
	Host    string `json:"host"`
	At      string `json:"at"`
	Applied int    `json:"applied"`
	Type    string `json:"type,omitempty"`
}

// ── input.permission ────────────────────────────────────────────

// InputPermissionIn input.permission 的入参。
type InputPermissionIn struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
}

// InputPermissionOut input.permission 的返回：granted 为辅助功能授权状态，
// 未授权时 hint 给出授权指引。
type InputPermissionOut struct {
	Host    string `json:"host"`
	At      string `json:"at"`
	Granted bool   `json:"granted"`
	Hint    string `json:"hint,omitempty"`
}

// InputEvent 把一条键鼠事件注入到本机或一台已配对设备。
//
// 本机走 input.Service.Inject；跨机走 internal/input 的 Client（通道操作 input.event）。
// 未授权 → err.input.permissionDenied（带指引）；对方操作权限为禁止 → 带设备名的
// err.input.permissionDenied；参数不合法 → err.input.invalidArgument。都不静默返回成功。
func (s *Service) InputEvent(ctx context.Context, in InputEventIn) (InputEventOut, error) {
	out := InputEventOut{At: s.at()}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	ev := input.Event{
		Type: strings.TrimSpace(in.Type),
		X:    in.X, Y: in.Y, DX: in.DX, DY: in.DY,
		Key: in.Key, Text: in.Text,
	}
	out.Type = ev.Type
	// 参数先在本机校验：不合法就别发出去，也避免把坏参数当成功。
	if verr := ev.Validate(); verr != nil {
		return out, verr
	}
	if local {
		out.Host = s.hostName()
		if ierr := s.inputSvc().Inject(ev); ierr != nil {
			return out, ierr
		}
		out.Applied = 1
		return out, nil
	}
	out.Host = peer.Name
	cli := s.inputCli()
	if cli == nil {
		return out, fmt.Errorf("%w：没有可用的键鼠注入客户端（缺少本机身份）", input.ErrUnsupported)
	}
	n, serr := cli.Send(ctx, peer, []input.Event{ev})
	if serr != nil {
		return out, serr
	}
	out.Applied = n
	return out, nil
}

// InputPermission 查键鼠注入的辅助功能授权状态（node 留空 = 本机）。
//
// 未授权时 Granted=false 且 Hint 给出「系统设置 → 隐私与安全性 → 辅助功能」指引；
// 对方操作权限为禁止时原样返回对方的拒绝（带设备名），不当成「已授权」。
func (s *Service) InputPermission(ctx context.Context, in InputPermissionIn) (InputPermissionOut, error) {
	out := InputPermissionOut{Host: s.hostName(), At: s.at()}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	if local {
		ok, perr := s.inputSvc().Permission()
		if perr != nil {
			return out, perr
		}
		out.Granted = ok
		if !ok {
			out.Hint = input.PermissionHint
		}
		return out, nil
	}
	out.Host = peer.Name
	var remote InputPermissionOut
	if cerr := s.caller(peer).Call(ctx, OpInputPerm, InputPermissionIn{}, &remote); cerr != nil {
		return out, cerr
	}
	remote.Host = nameOr(remote.Host, peer.Name)
	if remote.At == "" {
		remote.At = out.At
	}
	return remote, nil
}

// inputSvc 本机键鼠注入服务：优先用 main 注入的实例；未注入时按当前平台懒构造一个
// （注入服务本身无状态，只是包一层平台后端），避免工具因为没接线而假报「不可用」。
func (s *Service) inputSvc() *input.Service {
	if s != nil && s.Input != nil {
		return s.Input
	}
	return input.New(input.Options{Logger: s.log()})
}

// inputCli 跨机键鼠注入发起方：未注入但本机身份可用时懒构造一个。
func (s *Service) inputCli() *input.Client {
	if s.InputClient != nil {
		return s.InputClient
	}
	if s.Ident == nil {
		return nil
	}
	return input.NewClient(s.Ident, s.log())
}

// inputSvc 同 Service.inputSvc 的懒构造（被请求方侧）。
func (r *RemoteServer) inputSvc() *input.Service {
	if r != nil && r.Input != nil {
		return r.Input
	}
	return input.New(input.Options{Logger: r.log()})
}

// inputperm 被请求方的「辅助功能授权状态」实现（操作权限由 handle 包装器统一校验）。
func (r *RemoteServer) inputperm(_ context.Context, _ json.RawMessage) (any, error) {
	ok, err := r.inputSvc().Permission()
	if err != nil {
		return nil, err
	}
	out := InputPermissionOut{
		Host:    r.name(),
		At:      time.Now().UTC().Format(time.RFC3339Nano),
		Granted: ok,
	}
	if !ok {
		out.Hint = input.PermissionHint
	}
	return out, nil
}
