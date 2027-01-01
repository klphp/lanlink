package services

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/shared"
)

// ErrDeviceOffline 设备在配对记录里，但当前不在线（发现层没见过或已离线）。
var ErrDeviceOffline = errors.New("err.device.offline")

// remoteSharedTimeout 单次共享目录远端操作的整段超时（读大文件要多给点时间）。
const remoteSharedTimeout = 2 * time.Minute

// sharePeer 取已配对的设备并确认在线，返回它对应的共享目录客户端。
// 失败时直接带明确错误码（未配对 / 离线 / 后端没起来）。
func (s *LanlinkService) sharePeer(node string) (pair.Peer, *shared.Client, error) {
	if s == nil || s.peers == nil || s.ident == nil {
		return pair.Peer{}, nil, ErrUnavailable
	}
	id := strings.TrimSpace(node)
	if id == "" {
		return pair.Peer{}, nil, fmt.Errorf("%w: 缺少设备 ID", ErrDeviceNotPaired)
	}
	peer, ok := s.peers.Get(id)
	if !ok {
		return pair.Peer{}, nil, fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	if !s.deviceOnline(id) {
		return pair.Peer{}, nil, fmt.Errorf("%w: %s", ErrDeviceOffline, id)
	}
	return peer, shared.NewClient(s.ident), nil
}

// deviceOnline 设备是否在线；发现层不可用时不做拦截（交给拨号失败带回原因）。
func (s *LanlinkService) deviceOnline(id string) bool {
	if s.disc == nil {
		return true
	}
	for _, p := range s.disc.List() {
		if p.ID == id {
			return p.Online
		}
	}
	return false
}

// keyedError 保留原消息（键名只出现一次）但能按 errors.Is 认出 key。
//
// 直接用 fmt.Errorf("%w: %v", key, err) 会把键名再前置一遍，串里同一个键出现
// 两次（err.settings.fieldNotAllowed: 对方拒绝请求：err.settings.fieldNotAllowed…），
// 前端 formatError 会翻两遍。
type keyedError struct {
	key error
	msg string
}

func (e *keyedError) Error() string { return e.msg }
func (e *keyedError) Unwrap() error { return e.key }

// wrapKey 把 err 包成可按 errors.Is 认出 key 的形式，但不再重复键名：
// 消息里已含键名就整串沿用（键只在串里出现一次）；不含则原样返回。
func wrapKey(key error, err error) error {
	if err == nil || key == nil {
		return err
	}
	msg := err.Error()
	if !strings.Contains(msg, key.Error()) || strings.HasPrefix(msg, key.Error()) {
		return err
	}
	return &keyedError{key: key, msg: msg}
}

// mapSharedError 把通道带回来的错误原样透传：对方回的是 err.<域>.<名字> 键名，
// 这里只把它包成可 errors.Is 的形式，文案与键名都不改写。
func mapSharedError(err error) error {
	if err == nil {
		return nil
	}
	known := []error{
		shared.ErrPermissionDenied,
		shared.ErrAccessDenied,
		shared.ErrNotShared,
		shared.ErrPathEscape,
		shared.ErrBadPath,
		shared.ErrBadAccess,
		shared.ErrBadRequest,
		shared.ErrConfigNotFollow,
		pair.ErrPairPermissionDenied,
		pair.ErrLineTooLarge,
	}
	msg := err.Error()
	for _, k := range known {
		if strings.Contains(msg, k.Error()) {
			return wrapKey(k, err)
		}
	}
	return err
}

// RemoteSharedDirs 列出设备 node 开放了哪些共享目录及其权限档位。
// 对方操作权限为禁止时原样带回 err.shared.permissionDenied。
func (s *LanlinkService) RemoteSharedDirs(node string) ([]shared.Entry, error) {
	peer, client, err := s.sharePeer(node)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSharedTimeout)
	defer cancel()
	ents, err := client.List(ctx, peer)
	if err != nil {
		return nil, mapSharedError(err)
	}
	if ents == nil {
		ents = []shared.Entry{}
	}
	return ents, nil
}

// RemoteListDir 列出设备 node 上共享目录 dirID（对方共享根）内 relPath 下的目录项。
// relPath 留空 = 共享根目录。
func (s *LanlinkService) RemoteListDir(node, dirID, relPath string) ([]shared.FileEntry, error) {
	peer, client, err := s.sharePeer(node)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSharedTimeout)
	defer cancel()
	ents, err := client.ListDir(ctx, peer, dirID, relPath)
	if err != nil {
		return nil, mapSharedError(err)
	}
	if ents == nil {
		ents = []shared.FileEntry{}
	}
	return ents, nil
}

// RemoteReadFile 读回设备 node 上共享目录 dirID 内 relPath 的整个文件（分块读，口径同 shared.Client）。
func (s *LanlinkService) RemoteReadFile(node, dirID, relPath string) ([]byte, error) {
	peer, client, err := s.sharePeer(node)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSharedTimeout)
	defer cancel()
	data, err := client.ReadFile(ctx, peer, dirID, relPath)
	if err != nil {
		return nil, mapSharedError(err)
	}
	return data, nil
}

// RemoteWriteFile 把 data 写进设备 node 上共享目录 dirID 内的 relPath（新建或覆盖同名）。
// 对方该目录只有只读权限时回 err.shared.accessDenied。
func (s *LanlinkService) RemoteWriteFile(node, dirID, relPath string, data []byte) error {
	peer, client, err := s.sharePeer(node)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSharedTimeout)
	defer cancel()
	var buf [16]byte
	if _, rerr := rand.Read(buf[:]); rerr != nil {
		return fmt.Errorf("生成写入会话 ID 失败：%w", rerr)
	}
	if _, err := client.WriteFile(ctx, peer, dirID, relPath, hex.EncodeToString(buf[:]), data); err != nil {
		return mapSharedError(err)
	}
	return nil
}

// RemoteDelete 让设备 node 删掉共享目录 dirID 内的 relPath（对方只有全部权限才允许）。
func (s *LanlinkService) RemoteDelete(node, dirID, relPath string) error {
	peer, client, err := s.sharePeer(node)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSharedTimeout)
	defer cancel()
	if err := client.Remove(ctx, peer, dirID, relPath); err != nil {
		return mapSharedError(err)
	}
	return nil
}

// RemoteSetSharedDirAccess 改设备 node 上某个已有共享目录的权限档位（ro / rw / modify）。
// 对方操作权限为禁止回 err.shared.permissionDenied；配置修改权限不是跟随回
// err.settings.notFollow；目录不在共享列表里回 err.shared.notShared；取值非法回
// err.shared.badAccess。不增删目录。
//
// 成功 / 被拒两条路径的事件口径与 RemoteSetSettings 对齐：成功时通知对方与本机
// 窗口重拉（对方那台已开着的共享目录面板要刷新）；被拒（操作权限禁止 / 配置修改
// 权限不是跟随）时也发一条按设备的重拉事件，让本机面板看得到「被拒」这件事。
func (s *LanlinkService) RemoteSetSharedDirAccess(node, root, access string) error {
	peer, client, err := s.sharePeer(node)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSharedTimeout)
	defer cancel()
	if err := client.SetAccess(ctx, peer, root, access); err != nil {
		werr := mapSharedError(err)
		if errors.Is(werr, shared.ErrPermissionDenied) || errors.Is(werr, shared.ErrConfigNotFollow) {
			s.EmitRemoteSettingsChanged(peer.ID)
		}
		return werr
	}
	// 通知对方（去抖，不阻塞这条 RPC 的返回），再通知本机窗口按设备重拉。
	s.peerNotify.schedule([]pair.Peer{peer}, s.sendSettingsChanged)
	s.EmitRemoteSettingsChanged(peer.ID)
	s.EmitSettingsChanged()
	return nil
}
