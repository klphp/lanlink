package services

import (
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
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

func newSettingsNode(t *testing.T, name string, configMode string, opPerm func() string, lister ...settings.DirLister) *settingsNode {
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
	ropts := settings.RemoteServiceOptions{OpPerm: opPerm}
	if len(lister) > 0 {
		ropts.Lister = lister[0]
	}
	rs := settings.NewRemoteService(st, ropts)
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
func settingsTestPair(t *testing.T, configMode string, opPerm func() string, lister ...settings.DirLister) (*LanlinkService, *settingsNode, string) {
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
	node := newSettingsNode(t, "对方设备", configMode, opPerm, lister...)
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
		"receiveDir":    "~/Downloads/lanlink-incoming",
		"screenshotDir": "~/Pictures/lanlink-shots",
		"deviceName":    "改过的名字",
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
		cur.DeviceName != "改过的名字" ||
		cur.ScreenshotFormat != settings.FixedScreenshotFormat ||
		cur.ClipboardLimit != settings.FixedClipboardLimit {
		t.Fatalf("远程改后的设置没落盘：%+v", cur)
	}
	if cur.ConfigMode != settings.ConfigModeFollow || cur.OpPermission != settings.OpPermissionAllow {
		t.Fatalf("远程改动了不该动的字段：%+v", cur)
	}
	again, err := svc.RemoteGetSettings(nodeID)
	if err != nil {
		t.Fatalf("第二次 RemoteGetSettings: %v", err)
	}
	if again.DeviceName != "改过的名字" || again.ClipboardLimit != settings.FixedClipboardLimit {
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

// listDirTree 造一棵假目录树当「对方机器」的家目录：两个子目录 + 一个普通文件。
func listDirTree(t *testing.T) (home string, roots []string) {
	t.Helper()
	home = t.TempDir()
	for _, d := range []string{"文档", "图片"} {
		if err := os.MkdirAll(filepath.Join(home, d), 0o755); err != nil {
			t.Fatalf("建目录 %s: %v", d, err)
		}
	}
	if err := os.WriteFile(filepath.Join(home, "secret.txt"), []byte("不该出现在列目录结果里"), 0o600); err != nil {
		t.Fatalf("建文件: %v", err)
	}
	return home, []string{`C:\`, `E:\`}
}

func fakeLister(home string, roots []string) settings.DirLister {
	return settings.DirLister{
		Home:  func() string { return home },
		Roots: func() []string { return roots },
	}
}

// ⑧ 两道门都把 settings.listDir 挡住：deny 回 remoteDenied，自主回 notFollow，都不返回目录列表。
func TestRemoteListDirsGated(t *testing.T) {
	home, roots := listDirTree(t)

	svc, _, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionDeny
	}, fakeLister(home, roots))
	if _, err := svc.RemoteListDirs(nodeID, ""); !errors.Is(err, settings.ErrRemoteDenied) {
		t.Fatalf("deny 下 RemoteListDirs 应回 err.settings.remoteDenied，得到 %v", err)
	}

	svc2, _, nodeID2 := settingsTestPair(t, settings.ConfigModeLocal, func() string {
		return settings.OpPermissionAllow
	}, fakeLister(home, roots))
	if _, err := svc2.RemoteListDirs(nodeID2, ""); !errors.Is(err, settings.ErrNotFollow) {
		t.Fatalf("自主模式下 RemoteListDirs 应回 err.settings.notFollow，得到 %v", err)
	}
}

// ⑨ 跟随 + 允许：只列目录不列文件；~ 展开；不存在 → noSuchDir；是文件 → notDir；根层带盘符。
func TestRemoteListDirsListsOnlyDirs(t *testing.T) {
	home, roots := listDirTree(t)
	svc, _, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	}, fakeLister(home, roots))

	got, err := svc.RemoteListDirs(nodeID, "")
	if err != nil {
		t.Fatalf("RemoteListDirs(空路径): %v", err)
	}
	if got.Path != home || got.Home != home {
		t.Fatalf("空路径应落在对方家目录：path=%q home=%q，期望 %q", got.Path, got.Home, home)
	}
	// 排序是字节序（sort.Strings）："图片" 在 "文档" 之前，这里只核对集合。
	if len(got.Dirs) != 2 || got.Dirs[0] != "图片" || got.Dirs[1] != "文档" {
		t.Fatalf("只应列出两个子目录（不含文件），得到 %v", got.Dirs)
	}
	for _, d := range got.Dirs {
		if d == "secret.txt" {
			t.Fatalf("列目录结果里出现了文件名：%v", got.Dirs)
		}
	}
	if len(got.Roots) != 2 || got.Roots[0] != `C:\` {
		t.Fatalf("根层盘符应原样带回，得到 %v", got.Roots)
	}

	// ~ 展开成家目录
	got2, err := svc.RemoteListDirs(nodeID, "~")
	if err != nil {
		t.Fatalf("RemoteListDirs(~): %v", err)
	}
	if got2.Path != home {
		t.Fatalf("~ 应展开成家目录 %q，得到 %q", home, got2.Path)
	}

	// 子目录 ~/文档
	got3, err := svc.RemoteListDirs(nodeID, "~/文档")
	if err != nil {
		t.Fatalf("RemoteListDirs(~/文档): %v", err)
	}
	if got3.Path != filepath.Join(home, "文档") || len(got3.Dirs) != 0 {
		t.Fatalf("~/文档 应为空目录，得到 path=%q dirs=%v", got3.Path, got3.Dirs)
	}

	// 不存在的路径
	if _, err := svc.RemoteListDirs(nodeID, filepath.Join(home, "没这个目录")); !errors.Is(err, settings.ErrRemoteNoSuchDir) {
		t.Fatalf("不存在路径应回 err.remote.noSuchDir，得到 %v", err)
	}
	// 是文件不是目录
	if _, err := svc.RemoteListDirs(nodeID, filepath.Join(home, "secret.txt")); !errors.Is(err, settings.ErrRemoteNotDir) {
		t.Fatalf("文件路径应回 err.remote.notDir，得到 %v", err)
	}
}

// ⑩ 未知设备 / 离线设备：列目录沿用 err.pair.notPaired / err.device.offline。
func TestRemoteListDirsUnknownAndOffline(t *testing.T) {
	home, roots := listDirTree(t)
	svc, _, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
		return settings.OpPermissionAllow
	}, fakeLister(home, roots))

	if _, err := svc.RemoteListDirs("no-such-device", ""); !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("未知设备应回 err.pair.notPaired，得到 %v", err)
	}
	svc.disc = discovery.New(nil, discovery.Options{OwnID: "本机"})
	if _, err := svc.RemoteListDirs(nodeID, ""); !errors.Is(err, ErrDeviceOffline) {
		t.Fatalf("离线设备应回 err.device.offline，得到 %v", err)
	}
}

// ⑪ screenshotFormat / clipboardLimit 两项已固定，不在远程白名单里：
// 远端 patch 带这两个键时整单回 err.settings.fieldNotAllowed，一个字段都不落盘。
func TestRemoteSettingsRejectsFixedFields(t *testing.T) {
	cases := []struct {
		name  string
		patch map[string]any
	}{
		{"screenshotFormat", map[string]any{"screenshotFormat": settings.FormatJPEG}},
		{"clipboardLimit", map[string]any{"clipboardLimit": float64(42)}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, node, nodeID := settingsTestPair(t, settings.ConfigModeFollow, func() string {
				return settings.OpPermissionAllow
			})
			base, err := node.store.Get()
			if err != nil {
				t.Fatalf("取基线 Get: %v", err)
			}
			if base.ConfigMode != settings.ConfigModeFollow {
				t.Fatalf("基线配置应为 follow，实际 %q", base.ConfigMode)
			}
			// 同一单里混一个合法字段：必须整单拒，deviceName 也不能写进去。
			patch := map[string]any{"deviceName": "不该被写进去"}
			for k, v := range c.patch {
				patch[k] = v
			}
			err = svc.RemoteSetSettings(nodeID, patch)
			if !errors.Is(err, settings.ErrFieldNotAllowed) {
				t.Fatalf("带 %s 应回 err.settings.fieldNotAllowed，得到 %v", c.name, err)
			}
			if !strings.Contains(err.Error(), c.name) {
				t.Errorf("错误应点名 %s，实际: %v", c.name, err)
			}
			cur, err := node.store.Get()
			if err != nil {
				t.Fatalf("对方 store.Get: %v", err)
			}
			if cur.ScreenshotFormat != base.ScreenshotFormat ||
				cur.ClipboardLimit != base.ClipboardLimit ||
				cur.DeviceName != base.DeviceName {
				t.Fatalf("整单被拒后不该落任何字段：base=%+v cur=%+v", base, cur)
			}
		})
	}
}
