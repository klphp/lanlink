// Package mount 把「对方设备的某个共享目录」经本机回环 WebDAV 服务挂到 Finder 能看到的挂载点。
//
// 结构：本机起 127.0.0.1:0 的 HTTP 服务，路径前缀是 crypto/rand 生成的 token，
// 走 Basic 认证（用户名 / 密码同样随机），Handler 是 golang.org/x/net/webdav，
// 数据来自 webdavfs（经可信通道调对方 share.*）。不新开对外端口，也不落中间文件。
//
// 挂载点：<dataDir>/mounts/<设备ID>/<目录 hash>，用 /sbin/mount_webdav <url> <mountpoint> 挂上，
// 成功后 open 该挂载点。同一 (设备, 目录) 已挂载就直接 open，不重复挂。
package mount

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/webdavfs"
	"golang.org/x/net/webdav"
)

// FileSystemOptions 挂载一个共享目录需要的参数。
type FileSystemOptions struct {
	// Remote 远端共享目录操作（由调用方用共享目录客户端 + 设备绑定出来）。
	Remote webdavfs.Remote
	// Access 权限档（ro / rw / modify）。
	Access string
}

// MountInfo 一次挂载的结果，也给调用方用于日志。
type MountInfo struct {
	DeviceID   string
	Dir        string
	MountPoint string
	URL        string
}

type mounted struct {
	info    MountInfo
	server  *http.Server
	ln      net.Listener
	unmount func() error
}

// Manager 管理本机的挂载表（同一 (设备, 目录) 只挂一次）。
type Manager struct {
	mu    sync.Mutex
	byKey map[string]*mounted
	// opening 正在挂载中的 key → 完成通道。同一 key 的并发 Open 只有一个真正去做
	// （起服务、MkdirAll、mount_webdav），其余等它完成后复查 byKey 复用结果；
	// 否则两次并发会各起一个 HTTP 服务、重复 mount 同一挂载点，后到的还会把
	// 先挂的卸掉，留下一条孤儿的 server/ln 永不 Close。
	opening  map[string]*opening
	mounts   map[string]*mounted // 挂载点 → 挂载
	dataDir  string
	mountCmd string
	// umountCmd 卸载命令（默认 /sbin/umount；测试注入桩）。
	umountCmd string
	openCmd   func(path string) error
	dial      func(url string) error
	now       func() time.Time
}

// key 去重键：设备 ID + 目录路径。
func key(deviceID, dir string) string { return deviceID + "\x00" + dir }

// New 构造 Manager。dataDir = 应用数据目录（挂载点放它下面的 mounts/）。
func New(dataDir string) *Manager {
	return &Manager{
		byKey:    map[string]*mounted{},
		opening:  map[string]*opening{},
		mounts:   map[string]*mounted{},
		dataDir:  dataDir,
		mountCmd: "/sbin/mount_webdav",
		// umountCmd 同上。
		umountCmd: "/sbin/umount",
		openCmd:   defaultOpen,
		dial:      defaultDial,
		now:       time.Now,
	}
}

// Supported 本平台是否支持挂载（第一版只做 macOS）。
func Supported() bool { return runtime.GOOS == "darwin" }

// ErrUnsupported 本平台不支持挂载（第一版只做 macOS）。
var ErrUnsupported = errors.New("err.mount.unsupported")

func sha256Sum(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

// MountPoint 算挂载点：<dataDir>/mounts/<设备ID>/<目录 hash>。
func (m *Manager) MountPoint(deviceID, dir string) string {
	h := hex.EncodeToString(sha256Sum([]byte(dir)))[:16]
	return filepath.Join(m.dataDir, "mounts", sanitize(deviceID), h)
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			b.WriteRune(r)
		default:
			b.WriteRune('_')
		}
	}
	if b.Len() == 0 {
		return "dev"
	}
	return b.String()
}

// opening 一条正在挂载中的记录：done 关闭后 info / err 可读（两者在 close 前写入，
// 等待方拿到 <-done 之后读它们有 happens-before 保证）。
type opening struct {
	done chan struct{}
	info MountInfo
	err  error
}

// Open 挂载（或复用已有挂载）并打开挂载点。
//
// 同一 (设备, 目录) 已经挂过就直接 open，不重复起服务、不重复挂；
// 挂载点存在但不是我们挂的（上次崩了留下的）先 unmount 再重挂。
//
// 并发：同一个 key 只允许一个调用真正去挂（m.opening 登记），其余调用等它完成后
// 复用结果（成功 → 打开同一挂载点；失败 → 原样拿到同一个错误）。没有这层，
// 连点两次会各起一个 HTTP 服务、重复 mount 同一挂载点，后到的还会把先挂的卸掉，
// 先挂那次的 server/ln 就成孤儿永不 Close。
func (m *Manager) Open(deviceID, dir string, opts FileSystemOptions) (info MountInfo, err error) {
	if !Supported() {
		return MountInfo{}, ErrUnsupported
	}
	k := key(deviceID, dir)
	m.mu.Lock()
	if had, ok := m.byKey[k]; ok {
		info := had.info
		m.mu.Unlock()
		return m.reopen(info)
	}
	if op, busy := m.opening[k]; busy {
		m.mu.Unlock()
		<-op.done
		if op.err != nil {
			return MountInfo{}, op.err
		}
		return m.reopen(op.info)
	}
	op := &opening{done: make(chan struct{})}
	m.opening[k] = op
	m.mu.Unlock()

	// 收尾一律走 defer：mountNew 中途 panic 时也要把结果写回、把 opening 摘掉、
	// 关掉 done —— 否则等待方会永久阻塞在 <-op.done 上。
	defer func() {
		if r := recover(); r != nil {
			info, err = MountInfo{}, fmt.Errorf("挂载过程异常：%v", r)
		}
		m.mu.Lock()
		op.info, op.err = info, err
		delete(m.opening, k)
		close(op.done)
		m.mu.Unlock()
	}()

	info, err = m.mountNew(deviceID, dir, k, opts)
	if err != nil {
		return MountInfo{}, err
	}
	if err := m.openCmd(info.MountPoint); err != nil {
		// 挂上了但打开失败：保持挂载（用户还能从 Finder 进），把错误带回去。
		return info, fmt.Errorf("已挂载但打开挂载点失败：%w", err)
	}
	return info, nil
}

// reopen 打开一个已经挂好的挂载点。
func (m *Manager) reopen(info MountInfo) (MountInfo, error) {
	if err := m.openCmd(info.MountPoint); err != nil {
		return info, fmt.Errorf("打开已挂载目录失败：%w", err)
	}
	return info, nil
}

// mountNew 真正起服务 + mount_webdav 挂载那一段（只在 Open 抢到 key 时调用一次）。
func (m *Manager) mountNew(deviceID, dir, k string, opts FileSystemOptions) (MountInfo, error) {
	fs := webdavfs.New(opts.Remote, opts.Access)
	token, user, pass, err := randomToken()
	if err != nil {
		return MountInfo{}, fmt.Errorf("生成挂载凭证失败：%w", err)
	}
	h := &webdav.Handler{
		FileSystem: fs,
		LockSystem: webdav.NewMemLS(),
		Prefix:     "/" + token,
	}
	mux := http.NewServeMux()
	mux.Handle("/"+token+"/", basicAuth(webdavfs.WithAllow(h, fs.AllowedMethods()), user, pass))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return MountInfo{}, fmt.Errorf("起本机挂载服务失败：%w", err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = srv.Serve(ln) }()

	mp := m.MountPoint(deviceID, dir)
	url := "http://127.0.0.1:" + fmt.Sprint(ln.Addr().(*net.TCPAddr).Port) + "/" + token + "/"
	info := MountInfo{DeviceID: deviceID, Dir: dir, MountPoint: mp, URL: url}

	cleanup := func() {
		_ = srv.Close()
		_ = ln.Close()
		_ = os.RemoveAll(mp)
	}

	if err := os.MkdirAll(mp, 0o755); err != nil {
		cleanup()
		return MountInfo{}, fmt.Errorf("建挂载点失败：%w", err)
	}
	// 挂载点是上次崩了留下的（目录非空）：先卸再挂。新建的空目录不碰。
	if ents, rerr := os.ReadDir(mp); rerr == nil && len(ents) > 0 {
		if err := m.runUnmount(mp); err != nil && !isNotMounted(err) {
			cleanup()
			return MountInfo{}, fmt.Errorf("清理旧挂载点失败：%w", err)
		}
	}
	// 认证信息写进 URL：mount_webdav 支持 http://user:pass@host/ 这种写法。
	authedURL := "http://" + user + ":" + pass + "@" + strings.TrimPrefix(url, "http://")
	if out, err := exec.Command(m.mountCmd, authedURL, mp).CombinedOutput(); err != nil {
		cleanup()
		return MountInfo{}, fmt.Errorf("mount_webdav 失败：%v（%s）", err, strings.TrimSpace(string(out)))
	}
	rec := &mounted{info: info, server: srv, ln: ln, unmount: func() error { return m.runUnmount(mp) }}
	m.mu.Lock()
	m.byKey[k] = rec
	m.mounts[mp] = rec
	m.mu.Unlock()
	return info, nil
}

// runUnmount 卸载挂载点（没挂就返回错误，调用方用 isNotMounted 判断）。
func (m *Manager) runUnmount(mp string) error {
	if _, err := os.Stat(mp); err != nil {
		return nil
	}
	out, err := exec.Command(m.umountCmd, mp).CombinedOutput()
	if err != nil {
		msg := strings.ToLower(string(out))
		if strings.Contains(msg, "not currently mounted") || strings.Contains(msg, "no such file") {
			return nil
		}
		return fmt.Errorf("umount 失败：%v（%s）", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func isNotMounted(err error) bool { return err == nil }

// UnmountDevice 卸载某台设备的全部挂载（对方离线 / 设备被移除时调用）。
func (m *Manager) UnmountDevice(deviceID string) int {
	m.mu.Lock()
	var hit []*mounted
	for k, rec := range m.byKey {
		if rec.info.DeviceID == deviceID {
			hit = append(hit, rec)
			delete(m.byKey, k)
			delete(m.mounts, rec.info.MountPoint)
		}
	}
	m.mu.Unlock()
	for _, rec := range hit {
		m.teardown(rec)
	}
	return len(hit)
}

// UnmountDir 卸载某台设备的某个目录（该目录被对方移除时调用）。
func (m *Manager) UnmountDir(deviceID, dir string) bool {
	k := key(deviceID, dir)
	m.mu.Lock()
	rec, ok := m.byKey[k]
	if ok {
		delete(m.byKey, k)
		delete(m.mounts, rec.info.MountPoint)
	}
	m.mu.Unlock()
	if !ok {
		return false
	}
	m.teardown(rec)
	return true
}

// Close 退出应用时卸载全部挂载、关掉所有本机服务。
func (m *Manager) Close() {
	m.mu.Lock()
	recs := make([]*mounted, 0, len(m.byKey))
	for k, rec := range m.byKey {
		recs = append(recs, rec)
		delete(m.byKey, k)
		delete(m.mounts, rec.info.MountPoint)
	}
	m.mu.Unlock()
	for _, rec := range recs {
		m.teardown(rec)
	}
}

// teardown 卸载 + 关服务 + 删挂载点（顺序：先 umount 再删目录）。
//
// 卸载失败时**不删**挂载点：挂载还活着的话，os.RemoveAll 会顺着挂载点删到
// 对方的远端目录里去。只记一行 Warn 保留现场，留给下次 Open 时的
// 「旧挂载点先卸再挂」或用户手工 unmount 处理。
func (m *Manager) teardown(rec *mounted) {
	var uerr error
	if rec.unmount != nil {
		uerr = rec.unmount()
	} else {
		uerr = m.runUnmount(rec.info.MountPoint)
	}
	if uerr != nil {
		slog.Warn("卸载挂载点失败，保留挂载点不删", "mount", rec.info.MountPoint, "err", uerr)
	} else {
		_ = os.RemoveAll(rec.info.MountPoint)
	}
	if rec.server != nil {
		_ = rec.server.Close()
	}
	if rec.ln != nil {
		_ = rec.ln.Close()
	}
}

// Mounts 当前挂载的快照（周期刷新里核对设备在线 / 目录是否还在用）。
func (m *Manager) Mounts() []MountInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]MountInfo, 0, len(m.byKey))
	for _, rec := range m.byKey {
		out = append(out, rec.info)
	}
	return out
}

// Count 当前挂载数（测试用）。
func (m *Manager) Count() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.byKey)
}

// basicAuth 校验随机用户名 / 密码（常数时间比较）。
func basicAuth(next http.Handler, user, pass string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		if !ok ||
			subtle.ConstantTimeCompare([]byte(u), []byte(user)) != 1 ||
			subtle.ConstantTimeCompare([]byte(p), []byte(pass)) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="LanLink"`)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// randomToken 生成 URL 前缀 token + Basic 用户名 / 密码（都随机）。
func randomToken() (token, user, pass string, err error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", "", "", err
	}
	token = hex.EncodeToString(b[:])
	var c [8]byte
	if _, err := rand.Read(c[:]); err != nil {
		return "", "", "", err
	}
	user = "lanlink-" + hex.EncodeToString(c[:4])
	pass = hex.EncodeToString(c[:])
	return token, user, pass, nil
}

func defaultOpen(path string) error {
	return exec.Command("open", path).Run()
}

// defaultDial 拨一下本机服务，确认挂载前服务确实在听。
func defaultDial(url string) error {
	c, err := net.DialTimeout("tcp", strings.TrimPrefix(strings.SplitN(url, "/", 4)[2], "http://"), 2*time.Second)
	if err != nil {
		return err
	}
	return c.Close()
}
