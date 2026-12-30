package mcp

// 第三批工具的 Service 实现：全部复用已有后端（internal/screenshot、
// internal/remote、internal/transfer），这里只做参数校验、node 解析与
// 结果整理，不复制任何协议代码。

import (
	"context"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/uiapi"
)

// transferPermDenied 发送文件被对方拒绝时的错误码（来自 internal/transfer）。
const transferPermDenied = "err.transfer.permissionDenied"

// at 当前 UTC 时间戳（与 Local 的格式一致）。
func (s *Service) at() string {
	if s != nil && s.Local != nil {
		return s.Local.at()
	}
	return time.Now().UTC().Format(time.RFC3339Nano)
}

// hostName 本机显示名。
func (s *Service) hostName() string {
	if s != nil && s.Local != nil && strings.TrimSpace(s.Local.Host) != "" {
		return s.Local.Host
	}
	return "本机"
}

// ScreenshotList 列出某节点的显示器。node 留空 = 本机。
func (s *Service) ScreenshotList(ctx context.Context, in ScreenshotListIn) (ScreenshotListOut, error) {
	out := ScreenshotListOut{At: s.at(), Displays: []DisplayInfo{}}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	if local {
		out.Host = s.hostName()
		if s.Shot == nil {
			return out, errors.New(ErrRemoteFailed + "：本机截屏服务不可用")
		}
		ds, derr := s.Shot.Displays()
		if derr != nil {
			return out, derr
		}
		for _, d := range ds {
			out.Displays = append(out.Displays, DisplayInfo{
				ID: d.ID, Name: d.Name, Width: d.Width, Height: d.Height, Primary: d.Primary, Scale: d.Scale,
			})
		}
		return out, nil
	}

	out.Host = peer.Name
	if s.ShotRemote == nil {
		return out, errors.New(ErrRemoteFailed + "：没有可用的截屏客户端")
	}
	ds, derr := s.ShotRemote.Displays(ctx, peer)
	if derr != nil {
		return out, derr
	}
	for _, d := range ds {
		// 通道里的显示器信息不含缩放，记 0 表示未知（不编造）。
		out.Displays = append(out.Displays, DisplayInfo{
			ID: d.ID, Name: d.Name, Width: d.Width, Height: d.Height, Primary: d.Primary, Scale: 0,
		})
	}
	return out, nil
}

// ScreenshotCapture 抓某节点某块显示器的画面并保存到本机。display 留空 = 主屏。
//
// 权限不足 / 全黑帧由 screenshot 与 remote 包回明确错误（带错误码与指引），
// 这里原样透传：err.screenshot.permissionDenied / err.screenshot.blackFrame。
func (s *Service) ScreenshotCapture(ctx context.Context, in ScreenshotCaptureIn) (ScreenshotCaptureOut, error) {
	out := ScreenshotCaptureOut{At: s.at()}
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return out, err
	}
	display := strings.TrimSpace(in.Display)

	if local {
		out.Host = s.hostName()
		if s.Shot == nil {
			return out, errors.New(ErrRemoteFailed + "：本机截屏服务不可用")
		}
		id, perr := s.pickLocalDisplay(display)
		if perr != nil {
			return out, perr
		}
		img, cerr := s.Shot.Capture(id)
		if cerr != nil {
			return out, cerr
		}
		out.Path = img.Path
		out.Bytes = img.Size
		out.Width = img.Width
		out.Height = img.Height
		out.Format = img.Format
		out.Display = id
		return out, nil
	}

	out.Host = peer.Name
	if s.ShotRemote == nil {
		return out, errors.New(ErrRemoteFailed + "：没有可用的截屏客户端")
	}
	id, perr := s.pickRemoteDisplay(ctx, peer, display)
	if perr != nil {
		return out, perr
	}
	path, cerr := s.ShotRemote.Capture(ctx, peer, id)
	if cerr != nil {
		return out, cerr
	}
	out.Path = path
	out.Display = id
	if fi, serr := os.Stat(path); serr == nil {
		out.Bytes = int(fi.Size())
	}
	if f, oerr := os.Open(path); oerr == nil {
		if cfg, _, derr := image.DecodeConfig(f); derr == nil {
			out.Width, out.Height = cfg.Width, cfg.Height
		}
		_ = f.Close()
	}
	out.Format = strings.TrimPrefix(strings.ToLower(filepath.Ext(path)), ".")
	if out.Format == "jpg" {
		out.Format = "jpeg"
	}
	return out, nil
}

// pickLocalDisplay 本机：display 留空时取主屏（没有标主屏的取第一块）。
func (s *Service) pickLocalDisplay(display string) (string, error) {
	if display != "" {
		return display, nil
	}
	ds, err := s.Shot.Displays()
	if err != nil {
		return "", err
	}
	if len(ds) == 0 {
		return "", fmt.Errorf("%w：没有可用显示器", screenshot.ErrDisplayNotFound)
	}
	for _, d := range ds {
		if d.Primary {
			return d.ID, nil
		}
	}
	return ds[0].ID, nil
}

// pickRemoteDisplay 远端：display 留空时取对方的主屏。
func (s *Service) pickRemoteDisplay(ctx context.Context, peer pair.Peer, display string) (string, error) {
	if display != "" {
		return display, nil
	}
	ds, err := s.ShotRemote.Displays(ctx, peer)
	if err != nil {
		return "", err
	}
	if len(ds) == 0 {
		return "", fmt.Errorf("%w：对方没有可用显示器", screenshot.ErrDisplayNotFound)
	}
	for _, d := range ds {
		if d.Primary {
			return d.ID, nil
		}
	}
	return ds[0].ID, nil
}

// FileSend 把本机一个文件发给目标设备（node 必填）。
//
// 对方操作权限为禁止时，internal/transfer 的接收端会回绝并带回
// err.transfer.permissionDenied；这里补上对方设备名后原样返回。
func (s *Service) FileSend(ctx context.Context, in FileSendIn) (FileSendOut, error) {
	out := FileSendOut{At: s.at(), Host: s.hostName()}
	node := strings.TrimSpace(in.Node)
	if node == "" {
		return out, errors.New(ErrInvalidArgument + "：file.send 的 node 必填（要发给哪台设备）")
	}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：file.send 的 path 不能为空")
	}
	peer, local, err := s.resolve(node)
	if err != nil {
		return out, err
	}
	if local {
		return out, errors.New(ErrInvalidArgument + "：file.send 需要目标设备，不能发给自己")
	}
	if s.Sender == nil {
		return out, errors.New(ErrRemoteFailed + "：发送文件服务不可用")
	}
	out.Host = peer.Name

	id, serr := s.Sender.SendFile(ctx, peer, in.Path)
	out.TransferID = id
	if serr != nil {
		if strings.Contains(serr.Error(), transferPermDenied) {
			return out, fmt.Errorf("%s：对方设备（%s）的操作权限为禁止（%v）", transferPermDenied, peer.Name, serr)
		}
		return out, fmt.Errorf("%s：%v", ErrRemoteFailed, serr)
	}
	if t, ok := s.Sender.Get(id); ok {
		out.Bytes = t.Size
		out.Name = t.Name
	}
	return out, nil
}

// PermissionStatus 只查本机的授权状态（node 非空即报错）。
//
// 屏幕录制复用 screenshot.Service.PermissionStatus()，辅助功能复用
// uiapi.Service.Permission()（macOS AXIsProcessTrusted / Windows 恒为 true）；
// 服务缺失或查询报错时返回 unknown 并写明原因，不编造 true。
func (s *Service) PermissionStatus(_ context.Context, in PermissionStatusIn) (PermissionStatusOut, error) {
	out := PermissionStatusOut{
		Host:            s.hostName(),
		At:              s.at(),
		ScreenRecording: PermUnknown,
		Accessibility:   PermUnknown,
	}
	if strings.TrimSpace(in.Node) != "" {
		return out, errors.New(ErrInvalidArgument + "：permission.status 只查本机，node 必须留空")
	}
	if s.Shot == nil {
		out.ScreenRecordingReason = "本机截屏服务不可用"
	} else if ok, err := s.Shot.PermissionStatus(); err != nil {
		out.ScreenRecordingReason = err.Error()
	} else if ok {
		out.ScreenRecording = PermGranted
	} else {
		out.ScreenRecording = PermDenied
		out.ScreenRecordingReason = screenshot.PermissionHint
	}
	if s.UI == nil {
		out.AccessibilityReason = "本机界面树服务不可用"
	} else if ok, aerr := s.UI.Permission(); aerr != nil {
		out.AccessibilityReason = aerr.Error()
	} else if ok {
		out.Accessibility = PermGranted
	} else {
		out.Accessibility = PermDenied
		out.AccessibilityReason = uiapi.PermissionHint
	}
	return out, nil
}

// 编译期确认 remote / screenshot 两个包仍在本文件被引用（避免误删 import）。
var (
	_ = remote.Display{}
	_ = screenshot.PermissionHint
)
