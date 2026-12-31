package main

import (
	"context"
	"log/slog"
	"sync"

	"github.com/klphp/lanlink/internal/i18n"
	"github.com/klphp/lanlink/internal/mount"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/shared"
	"github.com/klphp/lanlink/internal/tray"
	"github.com/klphp/lanlink/internal/webdavfs"
)

// remoteMountSvc / remoteMountCache / remoteMountWins / remoteMountOpen 由 main 注入：
// 本机服务、托盘目录缓存、窗口管理器都在 main() 里是局部变量，挂载代码在包级
// 函数里用不到，所以启动时挂一份引用。
var (
	remoteMountSvc   *services.LanlinkService
	remoteMountCache func() map[string][]tray.RemoteSharedEntry
	// remoteMountWins 当前开着的窗口名（没有就返回空切片）。
	remoteMountWins func() []string
	// remoteMountOpen 按名字打开（或聚焦）一个窗口。
	remoteMountOpen func(name string) error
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
		// 文案只发 i18n 键（见 internal/i18n）：Go 侧不内置翻译表，词条在
		// frontend/src/i18n/locales/ 的 zh-CN / en-US 两份文件里，由前端 t() 翻。
		emitMountError(i18n.Err(i18n.ErrMountUnsupported, ""))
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
		emitMountError(i18n.Err(i18n.ErrMountFailed, err.Error()))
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

// emitMountError 挂载失败 / 不支持时把原因交给前端翻成当前语言显示（不静默）。
//
// 不再用 app.Dialog：Wails 原生对话框不经过前端 t()，只能把 i18n 键名原样
// 摆给用户看。这里改发事件，payload 是 i18n 键串，前端 formatError() 翻译后
// 渲染成一条提示条。
//
// 托盘常驻下可能一个窗口都没开（事件没人收）：先打开设置窗口，值同时留在
// 服务里（TakeMountError），窗口挂载完会来取走，保证这一点一下一定有反馈。
func emitMountError(err error) {
	if err == nil || remoteMountSvc == nil {
		return
	}
	msg := err.Error()
	slog.Warn("挂载共享目录提示（发往界面）", "msg", msg)
	if remoteMountWins != nil && len(remoteMountWins()) == 0 && remoteMountOpen != nil {
		if oerr := remoteMountOpen("settings"); oerr != nil {
			slog.Warn("为显示挂载提示打开设置窗口失败", "err", oerr)
		}
	}
	remoteMountSvc.EmitMountError(msg)
}

var _ webdavfs.Remote = mountRemote{}
