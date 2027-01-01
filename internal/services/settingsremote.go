package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
)

// remoteSettingsTimeout 单次远程读写设置的整段超时。
const remoteSettingsTimeout = 30 * time.Second

// 远程设置错误码：与 settings 包里服务端回的是同一批键名（err.settings.<名>），
// 客户端只做原样透传，不改写文案、不换码。
var (
	// ErrSettingsRemoteDenied 对方设备的操作权限为禁止，远程设置被拒。
	ErrSettingsRemoteDenied = settings.ErrRemoteDenied
	// ErrSettingsNotFollow 对方设备的配置修改权限不是「跟随」，不接受远程修改。
	ErrSettingsNotFollow = settings.ErrNotFollow
	// ErrSettingsFieldNotAllowed 该字段不允许远程修改（含配置修改权限 / 操作权限）。
	ErrSettingsFieldNotAllowed = settings.ErrFieldNotAllowed
)

// mapRemoteSettingsError 把通道带回的错误包成可 errors.Is 的形式，键名原样保留。
func mapRemoteSettingsError(err error) error {
	if err == nil {
		return nil
	}
	known := []error{
		settings.ErrRemoteDenied,
		settings.ErrNotFollow,
		settings.ErrFieldNotAllowed,
		settings.ErrRemoteNoSuchDir,
		settings.ErrRemoteNotDir,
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

// remoteSettingsPeer 取已配对设备并确认在线（口径与 sharePeer 一致）。
func (s *LanlinkService) remoteSettingsPeer(node string) (pair.Peer, error) {
	if s == nil || s.peers == nil || s.ident == nil {
		return pair.Peer{}, ErrUnavailable
	}
	id := strings.TrimSpace(node)
	if id == "" {
		return pair.Peer{}, fmt.Errorf("%w: 缺少设备 ID", ErrDeviceNotPaired)
	}
	peer, ok := s.peers.Get(id)
	if !ok {
		return pair.Peer{}, fmt.Errorf("%w: %s", ErrDeviceNotPaired, id)
	}
	if !s.deviceOnline(id) {
		return pair.Peer{}, fmt.Errorf("%w: %s", ErrDeviceOffline, id)
	}
	return peer, nil
}

// RemoteGetSettings 读设备 node 的当前设置（可信通道 settings.get）。
//
// 对方自己把关：操作权限 = 禁止回 err.settings.remoteDenied；
// 配置修改权限 != 跟随回 err.settings.notFollow。
// 未配对回 err.pair.notPaired，不在线回 err.device.offline。
func (s *LanlinkService) RemoteGetSettings(node string) (settings.Settings, error) {
	peer, err := s.remoteSettingsPeer(node)
	if err != nil {
		return settings.Settings{}, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSettingsTimeout)
	defer cancel()
	resp, err := pair.Call(ctx, peer.Addr, s.ident, peer, pair.Request{Op: settings.OpGet})
	if err != nil {
		return settings.Settings{}, mapRemoteSettingsError(err)
	}
	var out settings.Settings
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return settings.Settings{}, fmt.Errorf("解析对方设置失败：%w", err)
	}
	return out, nil
}

// RemoteSetSettings 改设备 node 的设置（可信通道 settings.set）。
//
// patch 的键是 settings 的 JSON 字段名（只有 receiveDir / screenshotDir /
// deviceName 可远程改）；配置修改权限、操作权限以及任何不在白名单里的键
// 都会被对方回绝并带回 err.settings.fieldNotAllowed。
// screenshotFormat、clipboardLimit 已固定（png / 99），不再在白名单里。
// 取值校验由对方复用本机 UpdateSettings 的那一套。
func (s *LanlinkService) RemoteSetSettings(node string, patch map[string]any) error {
	if len(patch) == 0 {
		return fmt.Errorf("%w: 缺少要改的字段", settings.ErrFieldNotAllowed)
	}
	peer, err := s.remoteSettingsPeer(node)
	if err != nil {
		return err
	}
	body, err := json.Marshal(map[string]any{"patch": patch})
	if err != nil {
		return fmt.Errorf("序列化设置补丁失败：%w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSettingsTimeout)
	defer cancel()
	if _, err := pair.Call(ctx, peer.Addr, s.ident, peer, pair.Request{Op: settings.OpSet, Body: body}); err != nil {
		werr := mapRemoteSettingsError(err)
		// 对方操作权限为禁止：本机面板与托盘也要立刻跟着重画（它的设置没变，
		// 但「被拒」这件事本机要看得到）。
		if errors.Is(werr, settings.ErrRemoteDenied) {
			s.EmitRemoteSettingsChanged(peer.ID)
		}
		return werr
	}
	// 改成功：通知对端本机面板重拉（只带设备 ID，不传字段），再通知本机窗口。
	s.notifyPeerSettingsChanged(peer)
	s.EmitRemoteSettingsChanged(peer.ID)
	s.EmitSettingsChanged()
	return nil
}

// notifyPeerSettingsChanged 改完对端设置后给对方发一条 settings.changed：
// 请求只带本机设备 ID，让对方去本地重拉；失败只记 warn，不影响本次修改结果。
func (s *LanlinkService) notifyPeerSettingsChanged(peer pair.Peer) {
	if s == nil || s.ident == nil {
		return
	}
	body, err := json.Marshal(map[string]string{"id": s.ident.ID})
	if err != nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSettingsTimeout)
	defer cancel()
	if _, err := pair.Call(ctx, peer.Addr, s.ident, peer, pair.Request{Op: settings.OpChanged, Body: body}); err != nil {
		slog.Warn("通知对方设置已变失败（对方界面可能未及时刷新）", "device", peer.ID, "err", err)
	}
}

// RemoteListDirs 列出设备 node 上的一个目录（可信通道 settings.listDir）。
//
// 只回子目录名与路径信息，不回文件名、大小、内容；path 空 = 对方家目录。
// 两道门与远端读写设置相同（对方操作权限禁止 / 配置修改权限不是跟随即回绝）；
// 路径不存在回 err.remote.noSuchDir，不是目录回 err.remote.notDir。
func (s *LanlinkService) RemoteListDirs(node, path string) (settings.DirListing, error) {
	peer, err := s.remoteSettingsPeer(node)
	if err != nil {
		return settings.DirListing{}, err
	}
	body, err := json.Marshal(map[string]any{"path": path})
	if err != nil {
		return settings.DirListing{}, fmt.Errorf("序列化列目录请求失败：%w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), remoteSettingsTimeout)
	defer cancel()
	resp, err := pair.Call(ctx, peer.Addr, s.ident, peer, pair.Request{Op: settings.OpListDir, Body: body})
	if err != nil {
		return settings.DirListing{}, mapRemoteSettingsError(err)
	}
	var out settings.DirListing
	if err := json.Unmarshal(resp.Body, &out); err != nil {
		return settings.DirListing{}, fmt.Errorf("解析列目录结果失败：%w", err)
	}
	return out, nil
}
