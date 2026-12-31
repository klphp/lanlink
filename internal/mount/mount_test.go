package mount

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/klphp/lanlink/internal/shared"
)

// fakeRemote 假的远端共享目录（只用来验证挂载层，不关心内容）。
type fakeRemote struct{}

func (fakeRemote) ListDir(context.Context, string) ([]shared.FileEntry, error) { return nil, nil }
func (fakeRemote) ReadFile(context.Context, string) ([]byte, error)            { return nil, nil }
func (fakeRemote) WriteFile(context.Context, string, []byte) error             { return nil }
func (fakeRemote) Delete(context.Context, string) error                        { return nil }

// 假挂载/卸载脚本：把调用次数追加到各自的计数文件里。
func fakeScript(t *testing.T, name string) (cmd string, count func() int) {
	t.Helper()
	dir := t.TempDir()
	logFile := filepath.Join(dir, "calls.log")
	path := filepath.Join(dir, name)
	script := fmt.Sprintf("#!/bin/sh\necho \"$@\" >> %q\nexit 0\n", logFile)
	if err := os.WriteFile(path, []byte(script), 0o755); err != nil {
		t.Fatalf("写假脚本失败：%v", err)
	}
	return path, func() int {
		b, err := os.ReadFile(logFile)
		if err != nil {
			return 0
		}
		return strings.Count(string(b), "\n")
	}
}

func TestMountPointStableAndSafe(t *testing.T) {
	m := New(t.TempDir())
	p1 := m.MountPoint("ba0f002d-08a2-4488-9886-0b2216f43337", "~/LanLink")
	p2 := m.MountPoint("ba0f002d-08a2-4488-9886-0b2216f43337", "~/LanLink")
	if p1 != p2 {
		t.Fatalf("同一设备+目录的挂载点应稳定：%q vs %q", p1, p2)
	}
	if want := filepath.Join(m.dataDir, "mounts"); !strings.HasPrefix(p1, want) {
		t.Fatalf("挂载点应在 dataDir/mounts 下，得到 %q", p1)
	}
	other := m.MountPoint("ba0f002d-08a2-4488-9886-0b2216f43337", "~/Other")
	if other == p1 {
		t.Fatalf("不同目录的挂载点不应相同")
	}
	evil := m.MountPoint("../../etc", "~/x")
	if evil != filepath.Clean(evil) {
		t.Fatalf("设备 ID 应被清洗，不能带 ..：%q", evil)
	}
	if !strings.HasPrefix(evil, filepath.Join(m.dataDir, "mounts")) {
		t.Fatalf("清洗后仍应在 mounts 目录内：%q", evil)
	}
}

func TestUnsupportedPlatform(t *testing.T) {
	if Supported() {
		t.Skip("darwin 走真挂载路径")
	}
	m := New(t.TempDir())
	if _, err := m.Open("dev", "~/x", FileSystemOptions{Remote: fakeRemote{}, Access: "ro"}); !errors.Is(err, ErrUnsupported) {
		t.Fatalf("非 darwin 应 ErrUnsupported，得到 %v", err)
	}
}

func TestOpenMountsOnceAndReuses(t *testing.T) {
	if !Supported() {
		t.Skip("只在 macOS 跑真 mount_webdav")
	}
	m := New(t.TempDir())
	mountCmd, mounts := fakeScript(t, "mount")
	umountCmd, umounts := fakeScript(t, "umount")
	m.mountCmd, m.umountCmd = mountCmd, umountCmd
	var opened []string
	m.openCmd = func(p string) error { opened = append(opened, p); return nil }

	info, err := m.Open("dev1", "~/LanLink", FileSystemOptions{Remote: fakeRemote{}, Access: "rw"})
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	if got := mounts(); got != 1 {
		t.Fatalf("应挂载 1 次，得到 %d", got)
	}
	if len(opened) != 1 || opened[0] != info.MountPoint {
		t.Fatalf("应打开挂载点 %q，得到 %v", info.MountPoint, opened)
	}
	if m.Count() != 1 {
		t.Fatalf("挂载表应有 1 条，得到 %d", m.Count())
	}
	if !strings.Contains(info.URL, "http://") || !strings.Contains(info.URL, "127.0.0.1:") {
		t.Fatalf("挂载 URL 应是本机回环地址，得到 %q", info.URL)
	}

	// 同一 (设备, 目录) 再点：不重复挂，只再 open 一次。
	if _, err := m.Open("dev1", "~/LanLink", FileSystemOptions{Remote: fakeRemote{}, Access: "rw"}); err != nil {
		t.Fatalf("重复 Open 失败：%v", err)
	}
	if got := mounts(); got != 1 {
		t.Fatalf("同一目录不应重复挂载，挂载次数=%d", got)
	}
	if len(opened) != 2 {
		t.Fatalf("重复点击应再打开一次，打开次数=%d", len(opened))
	}

	// 另一个目录 → 另起一份（挂载点不同）。
	if _, err := m.Open("dev1", "~/Other", FileSystemOptions{Remote: fakeRemote{}, Access: "ro"}); err != nil {
		t.Fatalf("第二个目录 Open 失败：%v", err)
	}
	if got := mounts(); got != 2 {
		t.Fatalf("不同目录应各挂一次，挂载次数=%d", got)
	}
	if m.Count() != 2 {
		t.Fatalf("挂载表应有 2 条，得到 %d", m.Count())
	}
	// 卸载命令只在清理旧挂载点时调用（这里挂载点是新建的空目录，不该调用）。
	if got := umounts(); got != 0 {
		t.Fatalf("新建挂载点不应触发 umount，得到 %d 次", got)
	}
}

func TestUnmountDeviceAndClose(t *testing.T) {
	if !Supported() {
		t.Skip("只在 macOS 跑")
	}
	m := New(t.TempDir())
	mountCmd, mounts := fakeScript(t, "mount")
	umountCmd, umounts := fakeScript(t, "umount")
	m.mountCmd, m.umountCmd = mountCmd, umountCmd
	m.openCmd = func(string) error { return nil }

	info, err := m.Open("dev1", "~/LanLink", FileSystemOptions{Remote: fakeRemote{}, Access: "modify"})
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	if _, err := m.Open("dev2", "~/x", FileSystemOptions{Remote: fakeRemote{}, Access: "ro"}); err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	if mounts() != 2 || m.Count() != 2 {
		t.Fatalf("应挂 2 个，mounts=%d count=%d", mounts(), m.Count())
	}

	if n := m.UnmountDevice("dev1"); n != 1 {
		t.Fatalf("UnmountDevice 应卸 1 个，得到 %d", n)
	}
	if umounts() != 1 {
		t.Fatalf("应调用 1 次 umount，得到 %d", umounts())
	}
	if _, err := os.Stat(info.MountPoint); !os.IsNotExist(err) {
		t.Fatalf("卸载后挂载点应被删掉：%v", err)
	}
	if m.Count() != 1 {
		t.Fatalf("dev1 卸完应剩 1 条，得到 %d", m.Count())
	}

	m.Close()
	if umounts() != 2 {
		t.Fatalf("Close 应再卸 1 个，累计 umount=%d", umounts())
	}
	if m.Count() != 0 {
		t.Fatalf("Close 后挂载表应为空，得到 %d", m.Count())
	}
}

func TestOpenFailsWithClearErrorWhenMountFails(t *testing.T) {
	if !Supported() {
		t.Skip("只在 macOS 跑")
	}
	m := New(t.TempDir())
	dir := t.TempDir()
	bad := filepath.Join(dir, "bad.sh")
	if err := os.WriteFile(bad, []byte("#!/bin/sh\necho \"boom\" >&2\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.mountCmd = bad
	m.umountCmd, _ = fakeScript(t, "umount")
	m.openCmd = func(string) error { return nil }

	_, err := m.Open("dev1", "~/x", FileSystemOptions{Remote: fakeRemote{}, Access: "ro"})
	if err == nil {
		t.Fatalf("mount_webdav 失败时应回错误")
	}
	if !strings.Contains(err.Error(), "mount_webdav") || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("错误应点名 mount_webdav 失败并带上输出，得到 %v", err)
	}
	if m.Count() != 0 {
		t.Fatalf("挂载失败不应留在挂载表里，得到 %d", m.Count())
	}
	if runtime.GOOS != "darwin" {
		t.Skip("")
	}
}

// 同一 (设备, 目录) 两个 goroutine 同时 Open：只起一个服务、只 mount 一次，
// 两个调用都拿到同一个挂载点（P1-1：之前锁内查 byKey 后立刻解锁，两边都查不到
// 会各起一个服务、重复挂载，后到的还会把先挂的卸掉，留下孤儿 server/ln）。
func TestOpenConcurrentSameKeyMountsOnce(t *testing.T) {
	if !Supported() {
		t.Skip("只在 macOS 跑真 mount_webdav")
	}
	m := New(t.TempDir())
	// 挂载脚本睡 150ms，保证第二个 goroutine 在第一个还没写完 byKey 时进来。
	dir := t.TempDir()
	slow := filepath.Join(dir, "slow.sh")
	logFile := filepath.Join(dir, "calls.log")
	script := fmt.Sprintf("#!/bin/sh\nsleep 0.15\necho \"$@\" >> %q\nexit 0\n", logFile)
	if err := os.WriteFile(slow, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	m.mountCmd = slow
	m.umountCmd, _ = fakeScript(t, "umount")
	var openMu sync.Mutex
	opened := 0
	m.openCmd = func(string) error { openMu.Lock(); opened++; openMu.Unlock(); return nil }

	const n = 2
	type res struct {
		info MountInfo
		err  error
	}
	got := make(chan res, n)
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		go func() {
			<-start
			info, err := m.Open("dev1", "~/LanLink", FileSystemOptions{Remote: fakeRemote{}, Access: "rw"})
			got <- res{info, err}
		}()
	}
	close(start)
	var first res
	for i := 0; i < n; i++ {
		r := <-got
		if r.err != nil {
			t.Fatalf("并发 Open 失败：%v", r.err)
		}
		if i == 0 {
			first = r
		} else if r.info.MountPoint != first.info.MountPoint || r.info.URL != first.info.URL {
			t.Fatalf("并发 Open 应复用同一挂载，得到 %+v vs %+v", r.info, first.info)
		}
	}
	b, _ := os.ReadFile(logFile)
	if mounts := strings.Count(string(b), "\n"); mounts != 1 {
		t.Fatalf("同一 key 并发 Open 只应 mount 1 次，实际 %d 次", mounts)
	}
	if m.Count() != 1 {
		t.Fatalf("挂载表应只有 1 条，得到 %d", m.Count())
	}
	openMu.Lock()
	gotOpened := opened
	openMu.Unlock()
	if gotOpened != n {
		t.Fatalf("每个调用都应打开一次挂载点，应 %d 次，得到 %d", n, gotOpened)
	}
}

// 挂载 URL 不能带 userinfo：macOS 的 /sbin/mount_webdav 对 http://user:pass@host/
// 直接回 EINVAL（退出码 22），凭证只能靠路径里的随机 token。
func TestMountURLHasNoUserinfoAndTokenPathIsOnlyCredential(t *testing.T) {
	if !Supported() {
		t.Skip("只在 macOS 跑真 mount_webdav")
	}
	m := New(t.TempDir())
	mountCmd, _ := fakeScript(t, "mount")
	umountCmd, _ := fakeScript(t, "umount")
	m.mountCmd, m.umountCmd = mountCmd, umountCmd
	m.openCmd = func(string) error { return nil }

	info, err := m.Open("dev1", "~/LanLink", FileSystemOptions{Remote: fakeRemote{}, Access: "rw"})
	if err != nil {
		t.Fatalf("Open 失败：%v", err)
	}
	if strings.Contains(info.URL, "@") {
		t.Fatalf("挂载 URL 不能带 userinfo（@），得到 %q", info.URL)
	}
	if !strings.HasPrefix(info.URL, "http://127.0.0.1:") {
		t.Fatalf("挂载 URL 应是本机回环地址，得到 %q", info.URL)
	}

	// 带 token 的路径、不带任何 Authorization 头：能通（PROPFIND 目录回 207）。
	req, err := http.NewRequest("PROPFIND", info.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Depth", "1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("请求本机挂载服务失败：%v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("带 token 路径且无 Authorization 头应 207，得到 %d", resp.StatusCode)
	}
	if got := req.Header.Get("Authorization"); got != "" {
		t.Fatalf("测试请求不应带 Authorization 头，得到 %q", got)
	}

	// 不带 token 的路径一律 404。
	base := info.URL[:strings.LastIndex(strings.TrimSuffix(info.URL, "/"), "/")]
	for _, p := range []string{base + "/", base + "/other/", base + "/" + "0"} {
		r2, err := http.NewRequest("PROPFIND", p, nil)
		if err != nil {
			t.Fatal(err)
		}
		resp2, err := http.DefaultClient.Do(r2)
		if err != nil {
			t.Fatalf("请求 %s 失败：%v", p, err)
		}
		resp2.Body.Close()
		if resp2.StatusCode != http.StatusNotFound {
			t.Fatalf("不带 token 的路径 %s 应 404，得到 %d", p, resp2.StatusCode)
		}
	}
	m.Close()
}
