package main

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"sync"

	"github.com/klphp/lanlink/internal/mount"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/shared"
	"github.com/klphp/lanlink/internal/tray"
	"github.com/klphp/lanlink/internal/webdavfs"
	"github.com/wailsapp/wails/v3/pkg/application"
)

// remoteMountSvc / remoteMountCache 由 main 注入：本机服务与托盘目录缓存都在
// main() 里是局部变量，挂载代码在包级函数里用不到，所以启动时挂一份引用。
var (
	remoteMountSvc   *services.LanlinkService
	remoteMountCache func() map[string][]tray.RemoteSharedEntry
)

// mountMgr 本机挂载表：托盘「共享目录 ▸ 设备 ▸ 目录」点目录时挂一次，
// 同一 (设备, 目录) 再点只打开挂载点、不重复挂。nil = 还没初始化（懒建）。
var mountMgr struct {
	mu sync.Mutex
	m  *mount.Manager
}

// mountManager 懒建挂载管理器（挂载点放应用数据目录下 mounts/）。
func mountManager() *mount.Manager {
	mountMgr.mu.Lock()
	defer mountMgr.mu.Unlock()
	if mountMgr.m == nil {
		mountMgr.m = mount.New(userDataDir())
	}
	return mountMgr.m
}

// closeRemoteMounts 退出应用时卸载全部挂载。
func closeRemoteMounts() {
	mountMgr.mu.Lock()
	m := mountMgr.m
	mountMgr.mu.Unlock()
	if m != nil {
		m.Close()
	}
}

// mountRemote 把 LanlinkService 的远程共享目录方法适配成 webdavfs.Remote。
type mountRemote struct {
	svc  *services.LanlinkService
	node string
	root string
}

func (r mountRemote) ListDir(ctx context.Context, rel string) ([]shared.FileEntry, error) {
	ents, err := r.svc.RemoteListDir(r.node, r.root, rel)
	if err != nil {
		return nil, err
	}
	out := make([]shared.FileEntry, 0, len(ents))
	for _, e := range ents {
		out = append(out, shared.FileEntry{Name: e.Name, IsDir: e.IsDir, Size: e.Size, ModTime: e.ModTime})
	}
	return out, nil
}

func (r mountRemote) ReadFile(ctx context.Context, rel string) ([]byte, error) {
	return r.svc.RemoteReadFile(r.node, r.root, rel)
}

func (r mountRemote) WriteFile(ctx context.Context, rel string, data []byte) error {
	return r.svc.RemoteWriteFile(r.node, r.root, rel, data)
}

func (r mountRemote) Delete(ctx context.Context, rel string) error {
	return r.svc.RemoteDelete(r.node, r.root, rel)
}

// openRemoteSharedDir 托盘点「共享目录 ▸ 设备 ▸ 目录」时：挂载（或复用挂载）并打开挂载点。
//
// 失败按「说清原因」处理：记一行 Warn，并在 macOS 上把原因写进挂载点同级的
// 日志；Windows（这一版不挂载）给一个明确的说明对话框，不让点击变成没反应。
func openRemoteSharedDir(dev services.Device, dir string) {
	if !mount.Supported() {
		slog.Info("挂载共享目录：本平台暂不支持", "device", dev.ID, "dir", dir)
		showMountUnsupported()
		return
	}
	access := remoteSharedAccess(dev.ID, dir)
	remote := mountRemote{svc: remoteMountSvc, node: dev.ID, root: dir}
	info, err := mountManager().Open(dev.ID, dir, mount.FileSystemOptions{
		Remote: remote,
		Access: access,
	})
	if err != nil {
		slog.Warn("挂载对方共享目录失败", "device", dev.ID, "dir", dir, "err", err)
		showMountError(err)
		return
	}
	slog.Info("已挂载对方共享目录", "device", dev.ID, "dir", dir, "mount", info.MountPoint)
}

// remoteSharedAccess 从托盘目录缓存里取这个目录的权限档（取不到按只读，最保守）。
func remoteSharedAccess(deviceID, dir string) string {
	if remoteMountCache == nil {
		return "ro"
	}
	ents := remoteMountCache()[deviceID]
	for _, e := range ents {
		if e.Path == dir && e.Access != "" {
			return e.Access
		}
	}
	return "ro"
}

// syncRemoteMounts 周期刷新里调用：设备离线 / 目录被对方移除时卸载对应挂载。
func syncRemoteMounts(devices []services.Device) {
	mountMgr.mu.Lock()
	m := mountMgr.m
	mountMgr.mu.Unlock()
	if m == nil {
		return
	}
	online := make(map[string]bool, len(devices))
	for _, d := range devices {
		if d.Online {
			online[d.ID] = true
		}
	}
	cache := map[string][]tray.RemoteSharedEntry{}
	if remoteMountCache != nil {
		cache = remoteMountCache()
	}
	for _, info := range m.Mounts() {
		if !online[info.DeviceID] {
			if m.UnmountDevice(info.DeviceID) > 0 {
				slog.Info("对方设备离线，已卸载共享目录", "device", info.DeviceID)
			}
			continue
		}
		found := false
		for _, e := range cache[info.DeviceID] {
			if e.Path == info.Dir {
				found = true
				break
			}
		}
		if !found && len(cache[info.DeviceID]) > 0 {
			if m.UnmountDir(info.DeviceID, info.Dir) {
				slog.Info("对方移除了共享目录，已卸载", "device", info.DeviceID, "dir", info.Dir)
			}
		}
	}
}

// mountDialogText 选一句用户能看懂的话（按当前语言环境：中文环境给中文，其余给英文）。
func mountDialogText(zh, en string) string {
	for _, k := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		if strings.Contains(strings.ToLower(os.Getenv(k)), "zh") {
			return zh
		}
	}
	return en
}

// showMountUnsupported Windows（本版不挂载）点目录项时给一句明确提示。
func showMountUnsupported() {
	app := application.Get()
	if app == nil {
		return
	}
	app.Dialog.Info().
		SetTitle("LanLink").
		SetMessage(mountDialogText(
			"这个版本在 Windows 上还不支持把对方的共享目录挂到资源管理器；请在对方设备的设置页查看共享目录。",
			"This version can't mount the other device's shared folder on Windows yet; view it from that device's settings page.",
		)).
		Show()
}

// showMountError 挂载失败时把原因明确告诉用户（不静默）。
func showMountError(err error) {
	app := application.Get()
	if app == nil {
		return
	}
	app.Dialog.Error().
		SetTitle("LanLink").
		SetMessage(mountDialogText("挂载共享目录失败：", "Couldn't mount the shared folder: ") + err.Error()).
		Show()
}

var _ webdavfs.Remote = mountRemote{}
