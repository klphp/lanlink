package services

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/klphp/lanlink/internal/discovery"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
)

// settingsNode 一台「对方设备」：本机设置存储 + 远程设置服务端 + 可信通道。
type settingsNode struct {
	ident *pair.Identity
	peers *pair.Peers
	srv   *pair.Server
	store *settings.Store
	dir   string
	name  string
}

func newSettingsNode(t *testing.T, name string, configMode string, opPerm func() string) *settingsNode {
	t.Helper()
	dir := t.TempDir()
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("OpenPeers: %v", err)
	}
	st, err := settings.New(dir)
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	if configMode != "" {
		if _, err := st.Patch(func(cur *settings.Settings) error {
			cur.ConfigMode = configMode
			return nil
		}); err != nil {
			t.Fatalf("把对方配置修改权限设成 %s 失败：%v", configMode, err)
		}
	}
	srv, err := pair.NewServer(ident, peers, pair.ServerOptions{Name: name, Port: -1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	rs := settings.NewRemoteService(st, settings.RemoteServiceOptions{OpPerm: opPerm})
	rs.Register(srv)
	return &settingsNode{ident: ident, peers: peers, srv: srv, store: st, dir: dir, name: name}
}

func (n *settingsNode) peerOf() pair.Peer {
	return pair.Peer{
		ID:     n.ident.ID,
		Name:   n.name,
		PubKey: base64.StdEncoding.EncodeToString(n.ident.PublicKey),
		Addr:   "127.0.0.1:" + strconv.Itoa(n.srv.Port()),
	}
}

// settingsTestPair 建一台本机 service + 一台对方节点，双方互配。
func settingsTestPair(t *testing.T, configMode string, opPerm func() string) (*LanlinkService, *settingsNode, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := settings.New(dir)
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	ident, err := pair.LoadOrCreateIdentity(dir)
	if err != nil {
		t.Fatalf("LoadOrCreateIdentity: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("OpenPeers: %v", err)
	}
	node := newSettingsNode(t, "对方设备", configMode, opPerm)
	if err := peers.Add(node.peerOf()); err != nil {
		t.Fatalf("本机添加对方: %v", err)
	}
	if err := node.peers.Add(pair.Peer{
		ID:     ident.ID,
		Name:   "本机",
		PubKey: base64.StdEncoding.EncodeToString(ident.PublicKey),
		Addr:   "127.0.0.1:1",
	}); err != nil {
		t.Fatalf("对方添加本机: %v", err)
	}
	svc := NewLanlinkService(st, nil, nil, nil, nil, peers)
	svc.AttachPairing(ident, nil, "本机")
	return svc, node, node.ident.ID
}

// settingsFileExists 对方机器的 settings.json 是否已经落盘。
func (n *settingsNode) settingsFileExists(t *testing.T) bool {
	t.Helper()
	_, err := os.Stat(filepath.Join(n.dir, "settings.json"))
	if err == nil {
		return true
	}
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	t.Fatalf("stat settings.json: %v", err)
	return false
}

// ① 本机操作权限=禁止：远程读、改都回 err.settings.remoteDenied，不落盘。
func TestRemoteSettingsDeniedByOpPermission(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionDeny
	})

	if _, err := svc.RemoteGetSettings(nodeID); !errors.Is(err, settings.ErrRemoteDenied) {
		t.Fatalf("deny 下 RemoteGetSettings 应回 err.settings.remoteDenied，得到 %v", err)
	}
	if err := svc.RemoteSetSettings(nodeID, map[string]any{"deviceName": "被改了"}); !errors.Is(err, settings.ErrRemoteDenied) {
		t.Fatalf("deny 下 RemoteSetSettings 应回 err.settings.remoteDenied，得到 %v", err)
	}
	cur, err := node.store.Get()
	if err != nil {
		t.Fatalf("对方 store.Get: %v", err)
	}
	if cur.DeviceName == "被改了" {
		t.Fatalf("deny 下对方设置被改动了：%+v", cur)
	}
}

// ② 被改方配置修改权限不是「跟随」：读、改都回 err.settings.notFollow。
func TestRemoteSettingsNotFollowRejected(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeLocal, func() string {
		return settings.OpPermissionAllow
	})

	if _, err := svc.RemoteGetSettings(nodeID); !errors.Is(err, settings.ErrNotFollow) {
		t.Fatalf("自主模式下 RemoteGetSettings 应回 err.settings.notFollow，得到 %v", err)
	}
	if err := svc.RemoteSetSettings(nodeID, map[string]any{"screenshotFormat": settings.FormatJPEG}); !errors.Is(err, settings.ErrNotFollow) {
		t.Fatalf("自主模式下 RemoteSetSettings 应回 err.settings.notFollow，得到 %v", err)
	}
	cur, err := node.store.Get()
	if err != nil {
		t.Fatalf("对方 store.Get: %v", err)
	}
	if cur.ScreenshotFormat != settings.FormatPNG {
		t.Fatalf("自主模式下对方设置被改动了：%+v", cur)
	}
}

// ③ 跟随 + 允许：settings.get 读得到、settings.set 能改常规字段并落盘。
func TestRemoteSettingsFollowGetAndSet(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})

	got, err := svc.RemoteGetSettings(nodeID)
	if err != nil {
		t.Fatalf("RemoteGetSettings: %v", err)
	}
	if got.ConfigMode != settings.ConfigModeFollow || got.OpPermission != settings.OpPermissionAllow {
		t.Fatalf("读回的设置不对：%+v", got)
	}
	if got.ClipboardLimit != settings.Default().ClipboardLimit {
		t.Fatalf("读回的 clipboardLimit 应等于对方默认值，得到 %d", got.ClipboardLimit)
	}

	want := map[string]any{
		"receiveDir":       "~/Downloads/lanlink-incoming",
		"screenshotDir":    "~/Pictures/lanlink-shots",
		"screenshotFormat": settings.FormatJPEG,
		"deviceName":       "改过的名字",
		"clipboardLimit":   float64(42),
	}
	if err := svc.RemoteSetSettings(nodeID, want); err != nil {
		t.Fatalf("RemoteSetSettings follow: %v", err)
	}
	// 落盘：新开一份 Store 从文件读回来。
	reread, err := settings.New(node.dir)
	if err != nil {
		t.Fatalf("重读 settings.New: %v", err)
	}
	cur, err := reread.Get()
	if err != nil {
		t.Fatalf("重读 Get: %v", err)
	}
	if cur.ReceiveDir != "~/Downloads/lanlink-incoming" ||
		cur.ScreenshotDir != "~/Pictures/lanlink-shots" ||
		cur.ScreenshotFormat != settings.FormatJPEG ||
		cur.DeviceName != "改过的名字" ||
		cur.ClipboardLimit != 42 {
		t.Fatalf("远程改后的设置没落盘：%+v", cur)
	}
	if cur.ConfigMode != settings.ConfigModeFollow || cur.OpPermission != settings.OpPermissionAllow {
		t.Fatalf("远程改动了不该动的字段：%+v", cur)
	}
	again, err := svc.RemoteGetSettings(nodeID)
	if err != nil {
		t.Fatalf("第二次 RemoteGetSettings: %v", err)
	}
	if again.DeviceName != "改过的名字" || again.ClipboardLimit != 42 {
		t.Fatalf("远程读回的值与写入不一致：%+v", again)
	}
}

// ④ configMode / opPermission 只能在本机改：远程改被拒且原值不变。
func TestRemoteSettingsRejectsModeAndPermission(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})

	if err := svc.RemoteSetSettings(nodeID, map[string]any{"opPermission": settings.OpPermissionDeny}); !errors.Is(err, settings.ErrFieldNotAllowed) {
		t.Fatalf("远程改 opPermission 应回 err.settings.fieldNotAllowed，得到 %v", err)
	}
	if err := svc.RemoteSetSettings(nodeID, map[string]any{"configMode": settings.ConfigModeLocal}); !errors.Is(err, settings.ErrFieldNotAllowed) {
		t.Fatalf("远程改 configMode 应回 err.settings.fieldNotAllowed，得到 %v", err)
	}
	// 白名单字段 + 禁止字段混在一起：整单拒绝，一个字段都不落盘。
	if err := svc.RemoteSetSettings(nodeID, map[string]any{
		"deviceName":   "顺带改的",
		"opPermission": settings.OpPermissionDeny,
	}); !errors.Is(err, settings.ErrFieldNotAllowed) {
		t.Fatalf("混入禁止字段应整单回 err.settings.fieldNotAllowed，得到 %v", err)
	}
	cur, err := node.store.Get()
	if err != nil {
		t.Fatalf("对方 store.Get: %v", err)
	}
	if cur.ConfigMode != settings.ConfigModeFollow || cur.OpPermission != settings.OpPermissionAllow {
		t.Fatalf("被拒后原值变了：%+v", cur)
	}
	if cur.DeviceName == "顺带改的" {
		t.Fatalf("整单拒绝时白名单字段也不该落盘：%+v", cur)
	}
}

// ⑤ 取值校验复用本机那一套：非法目录写法 / 非法格式都被拒。
func TestRemoteSettingsValidatesValues(t *testing.T) {
	svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})

	if err := svc.RemoteSetSettings(nodeID, map[string]any{"receiveDir": "relative/path"}); err == nil {
		t.Fatalf("相对路径的 receiveDir 应被拒")
	}
	if err := svc.RemoteSetSettings(nodeID, map[string]any{"screenshotFormat": "bmp"}); err == nil {
		t.Fatalf("不支持的 screenshotFormat 应被拒")
	}
	cur, err := node.store.Get()
	if err != nil {
		t.Fatalf("对方 store.Get: %v", err)
	}
	if cur.ReceiveDir == "relative/path" || cur.ScreenshotFormat == "bmp" {
		t.Fatalf("非法取值落盘了：%+v", cur)
	}
}

// ⑥ 未配对 / 空设备 ID。
func TestRemoteSettingsUnknownDevice(t *testing.T) {
	svc, _, _ := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})

	if _, err := svc.RemoteGetSettings("no-such-device"); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("未知设备 RemoteGetSettings 应回 err.pair.notPaired，得到 %v", err)
	}
	if err := svc.RemoteSetSettings("no-such-device", map[string]any{"deviceName": "x"}); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("未知设备 RemoteSetSettings 应回 err.pair.notPaired，得到 %v", err)
	}
	if _, err := svc.RemoteGetSettings(""); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("空设备 ID 应回 err.pair.notPaired，得到 %v", err)
	}
	if err := svc.RemoteSetSettings("", map[string]any{"deviceName": "x"}); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("空设备 ID RemoteSetSettings 应回 err.pair.notPaired，得到 %v", err)
	}
}

// ⑦ 已配对但离线：读、改都回 err.device.offline，不去拨号。
func TestRemoteSettingsDeviceOffline(t *testing.T) {
	svc, _, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	})
	// 发现层存在但没发现这台设备 → 视为离线。
	svc.disc = discovery.New(nil, discovery.Options{OwnID: "本机"})

	if _, err := svc.RemoteGetSettings(nodeID); !errors.Is(err, ErrDeviceOffline) {
		t.Fatalf("离线设备 RemoteGetSettings 应回 err.device.offline，得到 %v", err)
	}
	if err := svc.RemoteSetSettings(nodeID, map[string]any{"deviceName": "x"}); !errors.Is(err, ErrDeviceOffline) {
		t.Fatalf("离线设备 RemoteSetSettings 应回 err.device.offline，得到 %v", err)
	}
}
