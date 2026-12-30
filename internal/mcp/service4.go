package mcp

// 第四批工具的 Service 实现：display.list / window.list / ui.tree / ui.find。
//
//   - display.list 直接复用 ScreenshotList（internal/screenshot 的 Displays()，
//     跨机走 screen.displays 通道），不重复实现。
//   - window.list / ui.tree / ui.find 走 internal/uiapi：本机直接查，跨机走
//     mcp.windows / mcp.uitree / mcp.uifind，被请求方按本机「操作权限」自动应答
//     （禁止 -> err.mcp.permissionDenied 并写明对方设备名）。
//   - 缺「辅助功能」授权时 uiapi 回 err.uiapi.permissionDenied（带指引），这里原样透传，
//     绝不返回空列表当成功。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/klphp/lanlink/internal/uiapi"
)

// DisplayList 显示器列表：与 screenshot.list 同一份数据（display.list 的别名入口）。
func (s *Service) DisplayList(ctx context.Context, in DisplayListIn) (ScreenshotListOut, error) {
	return s.ScreenshotList(ctx, ScreenshotListIn{Node: in.Node})
}

// localUI 返回本机界面树服务；没有就报不可用（不静默返回空）。
func (s *Service) localUI() (*uiapi.Service, error) {
	if s == nil || s.UI == nil {
		return nil, errors.New(ErrRemoteFailed + "：本机界面树服务不可用")
	}
	return s.UI, nil
}

// WindowList 顶层窗口列表（按前后台顺序，front=true 为前台窗口）。
func (s *Service) WindowList(ctx context.Context, in WindowListIn) (WindowListOut, error) {
	out := WindowListOut{At: s.at(), Windows: []WindowInfo{}}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	if local {
		out.Host = s.hostName()
		ui, uerr := s.localUI()
		if uerr != nil {
			return out, uerr
		}
		ws, werr := ui.Windows()
		if werr != nil {
			return out, werr
		}
		for _, w := range ws {
			out.Windows = append(out.Windows, WindowInfo{
				Title: w.Title, App: w.App, PID: w.PID,
				X: w.X, Y: w.Y, Width: w.Width, Height: w.Height,
				Front: w.Front, WindowID: w.WindowID,
			})
		}
		return out, nil
	}
	var remote WindowListOut
	if err := s.caller(peer).Call(ctx, OpWindows, WindowListIn{}, &remote); err != nil {
		return out, err
	}
	remote.Host = nameOr(remote.Host, peer.Name)
	if remote.At == "" {
		remote.At = out.At
	}
	if remote.Windows == nil {
		remote.Windows = []WindowInfo{}
	}
	return remote, nil
}

// UITree 读某个应用的辅助功能树（缩进文本 + 计数）。app 留空 = 前台应用。
func (s *Service) UITree(ctx context.Context, in UITreeIn) (UITreeOut, error) {
	out := UITreeOut{At: s.at()}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	if local {
		out.Host = s.hostName()
		ui, uerr := s.localUI()
		if uerr != nil {
			return out, uerr
		}
		res, terr := ui.Tree(strings.TrimSpace(in.App), in.MaxDepth, in.MaxNodes)
		if terr != nil {
			return out, terr
		}
		out.App = in.App
		out.PID = res.PID
		out.Text = res.Text
		out.Nodes = res.Nodes
		out.Total = res.Total
		out.Truncated = res.Truncated
		return out, nil
	}
	req := in
	req.Node = ""
	var remote UITreeOut
	if err := s.caller(peer).Call(ctx, OpUITree, req, &remote); err != nil {
		return out, err
	}
	remote.Host = nameOr(remote.Host, peer.Name)
	if remote.At == "" {
		remote.At = out.At
	}
	return remote, nil
}

// UIFind 在辅助功能树里找节点。role / title / titleContains 至少给一个。
func (s *Service) UIFind(ctx context.Context, in UIFindIn) (UIFindOut, error) {
	out := UIFindOut{At: s.at(), Matches: []UIMatch{}}
	if strings.TrimSpace(in.Role) == "" && strings.TrimSpace(in.Title) == "" && strings.TrimSpace(in.TitleContains) == "" {
		return out, errors.New(ErrInvalidArgument + "：ui.find 至少要给 role / title / titleContains 之一")
	}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	if local {
		out.Host = s.hostName()
		ui, uerr := s.localUI()
		if uerr != nil {
			return out, uerr
		}
		res, ferr := ui.Find(strings.TrimSpace(in.App), in.Role, in.Title, in.TitleContains, in.MaxDepth)
		if ferr != nil {
			return out, ferr
		}
		out.App = in.App
		out.PID = res.PID
		out.Total = res.Total
		out.Truncated = res.Truncated
		for _, m := range res.Matches {
			out.Matches = append(out.Matches, UIMatch{
				Path: m.Path, Role: m.Role, Title: m.Title, Value: m.Value,
				X: m.X, Y: m.Y, Width: m.Width, Height: m.Height,
			})
		}
		return out, nil
	}
	req := in
	req.Node = ""
	var remote UIFindOut
	if err := s.caller(peer).Call(ctx, OpUIFind, req, &remote); err != nil {
		return out, err
	}
	remote.Host = nameOr(remote.Host, peer.Name)
	if remote.At == "" {
		remote.At = out.At
	}
	if remote.Matches == nil {
		remote.Matches = []UIMatch{}
	}
	return remote, nil
}

// ── RemoteServer 侧（被请求方）────────────────────────────────────

// windows 被请求方执行 window.list。
func (r *RemoteServer) windows(_ context.Context, body json.RawMessage) (any, error) {
	if _, err := decodeBody[WindowListIn](body); err != nil {
		return nil, err
	}
	return r.ui().WindowList(context.Background(), WindowListIn{})
}

func (r *RemoteServer) uitree(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[UITreeIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.ui().UITree(context.Background(), in)
}

func (r *RemoteServer) uifind(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[UIFindIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.ui().UIFind(context.Background(), in)
}

// ui 被请求方的界面树服务直通（不做额外包装：错误码由 uiapi 原样给出）。
func (r *RemoteServer) ui() *uiapiRemote {
	return &uiapiRemote{r: r}
}

// uiapiRemote 把 RemoteServer 的 uiapi.Service 包成与 Service 相同的方法集，
// 复用 Service 的本地实现（host/at 用被请求方自己的）。
type uiapiRemote struct{ r *RemoteServer }

func (u *uiapiRemote) svc() *Service {
	return &Service{Local: u.r.Local, UI: u.r.UI, Log: u.r.log()}
}

func (u *uiapiRemote) WindowList(ctx context.Context, in WindowListIn) (WindowListOut, error) {
	if u.r.UI == nil {
		return WindowListOut{}, errors.New(ErrRemoteFailed + "：本机界面树服务不可用")
	}
	return u.svc().WindowList(ctx, in)
}

func (u *uiapiRemote) UITree(ctx context.Context, in UITreeIn) (UITreeOut, error) {
	if u.r.UI == nil {
		return UITreeOut{}, errors.New(ErrRemoteFailed + "：本机界面树服务不可用")
	}
	return u.svc().UITree(ctx, in)
}

func (u *uiapiRemote) UIFind(ctx context.Context, in UIFindIn) (UIFindOut, error) {
	if u.r.UI == nil {
		return UIFindOut{}, errors.New(ErrRemoteFailed + "：本机界面树服务不可用")
	}
	return u.svc().UIFind(ctx, in)
}

// 编译期确认 uiapi 包在本文件被引用。
var _ = uiapi.Window{}
