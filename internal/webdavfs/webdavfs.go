// Package webdavfs 把对方设备的共享目录适配成 golang.org/x/net/webdav 的 FileSystem。
//
// 数据全部经现有可信通道（share.list / share.read / share.write / share.delete）走，
// 不新开端口、不落中间文件。三档权限严格映射：
//
//	ro     只允许读（GET / HEAD / PROPFIND）
//	rw     ro + 写（PUT）
//	modify rw + 删除（DELETE）
//
// share 协议没有「建子目录」「改名」两个操作，所以 Mkdir / Rename 固定返回
// webdav.ErrNotImplemented（handler 回 405），不为了它扩协议。
package webdavfs

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/klphp/lanlink/internal/shared"
	"golang.org/x/net/webdav"
)

// 权限档（与 shared.Entry.Access 同一口径）。
const (
	AccessReadOnly  = "ro"
	AccessReadWrite = "rw"
	AccessModify    = "modify"
)

// Remote 远端共享目录的最小操作集合。rel 是共享根内的相对路径（空 = 根）。
type Remote interface {
	ListDir(ctx context.Context, rel string) ([]shared.FileEntry, error)
	ReadFile(ctx context.Context, rel string) ([]byte, error)
	WriteFile(ctx context.Context, rel string, data []byte) error
	Delete(ctx context.Context, rel string) error
}

// FS 实现 webdav.FileSystem。
type FS struct {
	remote Remote
	access string
	now    func() time.Time
}

// New 构造 FS；access 不是 rw / modify 一律按只读处理。
func New(remote Remote, access string) *FS {
	if access != AccessReadWrite && access != AccessModify {
		access = AccessReadOnly
	}
	return &FS{remote: remote, access: access, now: time.Now}
}

// Access 返回生效的权限档。
func (f *FS) Access() string { return f.access }

func (f *FS) canWrite() bool  { return f.access == AccessReadWrite || f.access == AccessModify }
func (f *FS) canDelete() bool { return f.access == AccessModify }

// cleanRel 规范化 WebDAV 路径（"/a/b" → "a/b"，根 → ""）；任何一段是 ".." 视为越界。
func cleanRel(name string) (string, error) {
	if name != "" {
		for _, seg := range strings.Split(name, "/") {
			if seg == ".." {
				return "", &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
			}
		}
	}
	p := path.Clean("/" + name)
	if p == "/" {
		return "", nil
	}
	return strings.TrimPrefix(p, "/"), nil
}

// entryInfo 目录项的 os.FileInfo。
type entryInfo struct {
	name string
	dir  bool
	size int64
	mod  time.Time
}

func (e entryInfo) Name() string { return e.name }
func (e entryInfo) Size() int64  { return e.size }
func (e entryInfo) Mode() os.FileMode {
	if e.dir {
		return os.ModeDir | 0o555
	}
	return 0o444
}
func (e entryInfo) ModTime() time.Time { return e.mod }
func (e entryInfo) IsDir() bool        { return e.dir }
func (e entryInfo) Sys() any           { return nil }

func infoOf(e shared.FileEntry) os.FileInfo {
	size := e.Size
	if e.IsDir {
		size = 0
	}
	return entryInfo{name: e.Name, dir: e.IsDir, size: size, mod: e.ModTime}
}

var rootInfo = entryInfo{name: "/", dir: true}

// mapErr 把远端的「路径越界 / 不存在 / 权限拒绝」映射成 os 的错误，其余原样带回。
// 权限拒绝必须映射成 os.ErrPermission：x/net/webdav 的 handlePropfindError 只对
// errors.Is(err, os.ErrPermission) 或 *os.PathError 跳过错项，否则 207 响应已写出后
// 又追加 500，客户端列目录就报 I/O error（典型来源：Windows 的 System Volume Information）。
func mapErr(op, name string, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	if errors.Is(err, os.ErrPermission) || isPermissionText(msg) {
		return &os.PathError{Op: op, Path: name, Err: os.ErrPermission}
	}
	if strings.Contains(msg, shared.ErrPathEscape.Error()) || strings.Contains(msg, shared.ErrBadPath.Error()) {
		return &os.PathError{Op: op, Path: name, Err: os.ErrNotExist}
	}
	if strings.Contains(msg, os.ErrNotExist.Error()) || strings.Contains(msg, "no such file") {
		return &os.PathError{Op: op, Path: name, Err: os.ErrNotExist}
	}
	return err
}

// isPermissionText 认远端传回来的权限拒绝文案（对端报错过通道后只剩字符串，错误类型丢了）。
func isPermissionText(msg string) bool {
	low := strings.ToLower(msg)
	for _, s := range []string{
		shared.ErrPermissionDenied.Error(),
		"permission denied",
		"access is denied",
		"拒绝访问",
		"操作权限为禁止",
	} {
		if strings.Contains(low, strings.ToLower(s)) {
			return true
		}
	}
	return false
}

// findEntry 在父目录里找 rel（Stat / OpenFile 读的底座）。
func (f *FS) findEntry(ctx context.Context, name, rel string) (shared.FileEntry, bool, error) {
	parent := path.Dir(rel)
	if parent == "." {
		parent = ""
	}
	ents, err := f.remote.ListDir(ctx, parent)
	if err != nil {
		return shared.FileEntry{}, false, mapErr("stat", name, err)
	}
	base := path.Base(rel)
	for _, e := range ents {
		if e.Name == base {
			return e, true, nil
		}
	}
	return shared.FileEntry{}, false, nil
}

// Stat 实现 webdav.FileSystem。
func (f *FS) Stat(ctx context.Context, name string) (os.FileInfo, error) {
	rel, err := cleanRel(name)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		return rootInfo, nil
	}
	e, ok, err := f.findEntry(ctx, name, rel)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &os.PathError{Op: "stat", Path: name, Err: os.ErrNotExist}
	}
	return infoOf(e), nil
}

// Mkdir share 协议没有建子目录的操作，固定不支持（handler 回 405）。
func (f *FS) Mkdir(context.Context, string, os.FileMode) error {
	return webdav.ErrNotImplemented
}

// Rename share 协议没有改名的操作，固定不支持（handler 回 405）。
func (f *FS) Rename(context.Context, string, string) error {
	return webdav.ErrNotImplemented
}

// RemoveAll 删除（仅 modify 档允许；rw / ro 回权限错误）。
func (f *FS) RemoveAll(ctx context.Context, name string) error {
	rel, err := cleanRel(name)
	if err != nil {
		return err
	}
	if rel == "" || !f.canDelete() {
		return &os.PathError{Op: "remove", Path: name, Err: os.ErrPermission}
	}
	if err := f.remote.Delete(ctx, rel); err != nil {
		return mapErr("remove", name, err)
	}
	return nil
}

// OpenFile 读（文件 / 目录）或写（PUT）。写只在本机缓冲，Close 时整体写回。
func (f *FS) OpenFile(ctx context.Context, name string, flag int, perm os.FileMode) (webdav.File, error) {
	rel, err := cleanRel(name)
	if err != nil {
		return nil, err
	}
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE|os.O_TRUNC|os.O_APPEND) != 0 {
		if !f.canWrite() || rel == "" {
			return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrPermission}
		}
		wf := &writeFile{fs: f, ctx: ctx, name: name, rel: rel}
		if flag&os.O_APPEND != 0 {
			if data, rerr := f.remote.ReadFile(ctx, rel); rerr == nil {
				wf.buf.Write(data)
			}
		}
		return wf, nil
	}
	if rel == "" {
		return f.openDir(ctx, name, "")
	}
	e, ok, err := f.findEntry(ctx, name, rel)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, &os.PathError{Op: "open", Path: name, Err: os.ErrNotExist}
	}
	if e.IsDir {
		return f.openDir(ctx, name, rel)
	}
	data, err := f.remote.ReadFile(ctx, rel)
	if err != nil {
		return nil, mapErr("open", name, err)
	}
	return &memFile{Reader: bytes.NewReader(data), info: infoOf(e)}, nil
}

func (f *FS) openDir(ctx context.Context, name, rel string) (webdav.File, error) {
	ents, err := f.remote.ListDir(ctx, rel)
	if err != nil {
		return nil, mapErr("open", name, err)
	}
	infos := make([]os.FileInfo, 0, len(ents))
	for _, e := range ents {
		infos = append(infos, infoOf(e))
	}
	sort.Slice(infos, func(i, j int) bool { return infos[i].Name() < infos[j].Name() })
	nm := path.Base("/" + rel)
	if rel == "" {
		nm = "/"
	}
	return &dirFile{info: entryInfo{name: nm, dir: true}, entries: infos}, nil
}

// AllowedMethods 按权限档给出 OPTIONS 的 Allow 头。
func (f *FS) AllowedMethods() string {
	switch f.access {
	case AccessModify:
		return "OPTIONS, GET, HEAD, PROPFIND, PUT, DELETE"
	case AccessReadWrite:
		return "OPTIONS, GET, HEAD, PROPFIND, PUT"
	default:
		return "OPTIONS, GET, HEAD, PROPFIND"
	}
}

// WithAllow 按权限档改写响应里的 Allow 头：x/net/webdav 的 handler 按「文件 / 目录」
// 写死两套方法，不认权限档，所以要在这层覆盖。
func WithAllow(next http.Handler, methods string) http.Handler {
	if methods == "" {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodOptions {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(&allowWriter{ResponseWriter: w, allow: methods}, r)
		// handler 的 OPTIONS 分支只 Set 头、既不写 body 也不显式 WriteHeader，
		// 到 ServeHTTP 返回时响应头还没刷出去，这里再盖一次。
		w.Header().Set("Allow", methods)
	})
}

type allowWriter struct {
	http.ResponseWriter
	allow  string
	header bool
}

func (w *allowWriter) apply() {
	if !w.header {
		w.header = true
		w.ResponseWriter.Header().Set("Allow", w.allow)
	}
}

func (w *allowWriter) WriteHeader(code int) {
	w.apply()
	w.ResponseWriter.WriteHeader(code)
}

func (w *allowWriter) Write(b []byte) (int, error) {
	w.apply()
	return w.ResponseWriter.Write(b)
}

// dirFile 目录读取：Readdir 给条目，Read 是空（目录不是文件）。
type dirFile struct {
	info    os.FileInfo
	entries []os.FileInfo
	off     int
}

func (d *dirFile) Close() error              { return nil }
func (d *dirFile) Write([]byte) (int, error) { return 0, os.ErrPermission }
func (d *dirFile) Read([]byte) (int, error)  { return 0, io.EOF }

func (d *dirFile) Seek(offset int64, whence int) (int64, error) {
	if offset == 0 && whence == io.SeekStart {
		d.off = 0
	}
	return 0, nil
}

func (d *dirFile) Stat() (os.FileInfo, error) { return d.info, nil }

func (d *dirFile) Readdir(count int) ([]os.FileInfo, error) {
	if count <= 0 {
		out := d.entries[d.off:]
		d.off = len(d.entries)
		return out, nil
	}
	if d.off >= len(d.entries) {
		return nil, io.EOF
	}
	end := d.off + count
	if end > len(d.entries) {
		end = len(d.entries)
	}
	out := d.entries[d.off:end]
	d.off = end
	return out, nil
}

// memFile 只读文件（GET / HEAD 用）。
type memFile struct {
	*bytes.Reader
	info os.FileInfo
}

func (m *memFile) Close() error                       { return nil }
func (m *memFile) Write([]byte) (int, error)          { return 0, os.ErrPermission }
func (m *memFile) Stat() (os.FileInfo, error)         { return m.info, nil }
func (m *memFile) Readdir(int) ([]os.FileInfo, error) { return nil, io.EOF }

// writeFile PUT 的落地：本机缓冲，Close 时整体写回（share.write 本身是原子替换）。
type writeFile struct {
	fs     *FS
	ctx    context.Context
	name   string
	rel    string
	buf    bytes.Buffer
	closed bool
}

func (w *writeFile) Write(p []byte) (int, error) {
	if w.closed {
		return 0, os.ErrClosed
	}
	return w.buf.Write(p)
}

func (w *writeFile) Read([]byte) (int, error)           { return 0, io.EOF }
func (w *writeFile) Seek(int64, int) (int64, error)     { return 0, nil }
func (w *writeFile) Readdir(int) ([]os.FileInfo, error) { return nil, io.EOF }

func (w *writeFile) Stat() (os.FileInfo, error) {
	return entryInfo{name: path.Base(w.rel), size: int64(w.buf.Len()), mod: w.fs.now()}, nil
}

// Close 把缓冲的内容整体写回远端；PUT 成功与否在这里决定。
func (w *writeFile) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if err := w.fs.remote.WriteFile(w.ctx, w.rel, w.buf.Bytes()); err != nil {
		return mapErr("write", w.name, err)
	}
	return nil
}
