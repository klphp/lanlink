package webdavfs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/shared"
	"golang.org/x/net/webdav"
)

// 注释：假远端是一棵内存树，路径是共享根内的相对路径（""=根）。
type fakeRemote struct {
	mu    sync.Mutex
	dirs  map[string]bool
	files map[string][]byte
	// deny 某些目录 ListDir 直接返回错误（模拟远端权限拒绝）。
	deny map[string]error
}

func newFake() *fakeRemote {
	return &fakeRemote{dirs: map[string]bool{"": true}, files: map[string][]byte{}, deny: map[string]error{}}
}

func (f *fakeRemote) ListDir(_ context.Context, rel string) ([]shared.FileEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err, ok := f.deny[rel]; ok {
		return nil, err
	}
	if !f.dirs[rel] {
		return nil, os.ErrNotExist
	}
	var out []shared.FileEntry
	seen := map[string]bool{}
	for p := range f.dirs {
		if p == "" || p == rel {
			continue
		}
		if dirOf(p) == rel {
			base := path.Base(p)
			if !seen[base] {
				seen[base] = true
				out = append(out, shared.FileEntry{Name: base, IsDir: true, ModTime: time.Unix(1700000000, 0)})
			}
		}
	}
	for p, data := range f.files {
		if dirOf(p) == rel {
			base := path.Base(p)
			if !seen[base] {
				seen[base] = true
				out = append(out, shared.FileEntry{Name: base, Size: int64(len(data)), ModTime: time.Unix(1700000000, 0)})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (f *fakeRemote) ReadFile(_ context.Context, rel string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, ok := f.files[rel]
	if !ok {
		return nil, errors.New("no such file or directory")
	}
	cp := make([]byte, len(data))
	copy(cp, data)
	return cp, nil
}

func (f *fakeRemote) WriteFile(_ context.Context, rel string, data []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	f.files[rel] = cp
	return nil
}

func (f *fakeRemote) Delete(_ context.Context, rel string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.files[rel]; ok {
		delete(f.files, rel)
		return nil
	}
	if f.dirs[rel] {
		delete(f.dirs, rel)
		return nil
	}
	return errors.New("no such file or directory")
}

// dirOf 返回共享根内相对路径的父目录（顶层文件的父是 ""）。
func dirOf(p string) string {
	d := path.Dir(p)
	if d == "." {
		return ""
	}
	return d
}

func newServer(remote Remote, access string) *httptest.Server {
	fs := New(remote, access)
	h := &webdav.Handler{
		FileSystem: fs,
		LockSystem: webdav.NewMemLS(),
		Prefix:     "/tok",
	}
	mux := http.NewServeMux()
	mux.Handle("/tok/", WithAllow(http.StripPrefix("/tok", h), fs.AllowedMethods()))
	// StripPrefix 会先把 /tok 去掉，Prefix 就对不上了；这里用不 Strip 的写法更贴近真实用法。
	mux = http.NewServeMux()
	mux.Handle("/tok/", WithAllow(h, fs.AllowedMethods()))
	return httptest.NewServer(mux)
}

func do(t *testing.T, srv *httptest.Server, method, p, body string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(method, srv.URL+p, strings.NewReader(body))
	if err != nil {
		t.Fatalf("构造请求失败：%v", err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s 请求失败：%v", method, p, err)
	}
	return resp
}

func TestReadOnlyAllowsReadRejectsWriteAndDelete(t *testing.T) {
	remote := newFake()
	remote.files["a.txt"] = []byte("hello")
	srv := newServer(remote, AccessReadOnly)
	defer srv.Close()

	if got, want := New(remote, "whatever").Access(), AccessReadOnly; got != want {
		t.Fatalf("未知权限档应回落只读：got %q want %q", got, want)
	}

	// PROPFIND 列目录
	resp := do(t, srv, "PROPFIND", "/tok/", "", map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("只读 PROPFIND 应 207，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	// GET 读文件
	resp = do(t, srv, "GET", "/tok/a.txt", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("只读 GET 应 200，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	// PUT 被拒
	resp = do(t, srv, "PUT", "/tok/new.txt", "data", nil)
	if resp.StatusCode == http.StatusCreated || resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK {
		t.Fatalf("只读 PUT 不该成功，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, ok := remote.files["new.txt"]; ok {
		t.Fatalf("只读 PUT 不得落盘")
	}

	// DELETE 被拒
	resp = do(t, srv, "DELETE", "/tok/a.txt", "", nil)
	if resp.StatusCode < 400 {
		t.Fatalf("只读 DELETE 不该成功，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, ok := remote.files["a.txt"]; !ok {
		t.Fatalf("只读 DELETE 不得删文件")
	}

	// OPTIONS 的 Allow 收敛
	resp = do(t, srv, "OPTIONS", "/tok/", "", nil)
	allow := resp.Header.Get("Allow")
	resp.Body.Close()
	if strings.Contains(allow, "PUT") || strings.Contains(allow, "DELETE") {
		t.Fatalf("只读 OPTIONS Allow 不该含 PUT/DELETE，得到 %q", allow)
	}
	if !strings.Contains(allow, "PROPFIND") {
		t.Fatalf("只读 OPTIONS Allow 应含 PROPFIND，得到 %q", allow)
	}

	// MKCOL 不支持
	resp = do(t, srv, "MKCOL", "/tok/dir", "", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("MKCOL 应 405，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestReadWriteAllowsPutRejectsDelete(t *testing.T) {
	remote := newFake()
	remote.files["a.txt"] = []byte("hello")
	srv := newServer(remote, AccessReadWrite)
	defer srv.Close()

	resp := do(t, srv, "PUT", "/tok/new.txt", "written", nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("rw PUT 应成功，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
	if string(remote.files["new.txt"]) != "written" {
		t.Fatalf("rw PUT 应写入内容，得到 %q", remote.files["new.txt"])
	}

	resp = do(t, srv, "GET", "/tok/new.txt", "", nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("rw GET 新文件应 200，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	if _, ok := readOne(ctx(), srv, "/tok/new.txt"); !ok {
		t.Fatalf("rw 读完不该出错")
	}

	// DELETE 被拒
	resp = do(t, srv, "DELETE", "/tok/a.txt", "", nil)
	if resp.StatusCode < 400 {
		t.Fatalf("rw DELETE 不该成功，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, ok := remote.files["a.txt"]; !ok {
		t.Fatalf("rw DELETE 不得删文件")
	}

	// MKCOL 不支持
	resp = do(t, srv, "MKCOL", "/tok/dir", "", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("rw MKCOL 应 405，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	// OPTIONS 含 PUT 不含 DELETE
	resp = do(t, srv, "OPTIONS", "/tok/", "", nil)
	allow := resp.Header.Get("Allow")
	resp.Body.Close()
	if !strings.Contains(allow, "PUT") || strings.Contains(allow, "DELETE") {
		t.Fatalf("rw OPTIONS Allow 应为含 PUT 不含 DELETE，得到 %q", allow)
	}
}

func TestModifyAllowsPutDeleteAndPropfind(t *testing.T) {
	remote := newFake()
	remote.files["a.txt"] = []byte("hello")
	srv := newServer(remote, AccessModify)
	defer srv.Close()

	resp := do(t, srv, "PUT", "/tok/b.txt", "mod", nil)
	if resp.StatusCode != http.StatusCreated && resp.StatusCode != http.StatusNoContent {
		t.Fatalf("modify PUT 应成功，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = do(t, srv, "DELETE", "/tok/a.txt", "", nil)
	if resp.StatusCode != http.StatusNoContent && resp.StatusCode != http.StatusOK {
		t.Fatalf("modify DELETE 应成功，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
	if _, ok := remote.files["a.txt"]; ok {
		t.Fatalf("modify DELETE 应删掉文件")
	}

	resp = do(t, srv, "PROPFIND", "/tok/", "", map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("modify PROPFIND 应 207，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()

	resp = do(t, srv, "OPTIONS", "/tok/", "", nil)
	allow := resp.Header.Get("Allow")
	resp.Body.Close()
	if !strings.Contains(allow, "PUT") || !strings.Contains(allow, "DELETE") {
		t.Fatalf("modify OPTIONS Allow 应含 PUT 与 DELETE，得到 %q", allow)
	}

	// MKCOL 仍不支持（share 协议没有建目录）
	resp = do(t, srv, "MKCOL", "/tok/dir", "", nil)
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("modify MKCOL 应 405，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

func TestMkdirAndRenameNotImplemented(t *testing.T) {
	fs := New(newFake(), AccessModify)
	if err := fs.Mkdir(context.Background(), "/x", 0o755); !errors.Is(err, webdav.ErrNotImplemented) {
		t.Fatalf("Mkdir 应 ErrNotImplemented，得到 %v", err)
	}
	if err := fs.Rename(context.Background(), "/x", "/y"); !errors.Is(err, webdav.ErrNotImplemented) {
		t.Fatalf("Rename 应 ErrNotImplemented，得到 %v", err)
	}
}

func TestPathEscapeRejected(t *testing.T) {
	fs := New(newFake(), AccessModify)
	if _, err := cleanRel("/../etc/passwd"); err == nil {
		t.Fatalf("含 .. 的路径应被拒")
	} else if !errors.Is(err, os.ErrPermission) {
		t.Fatalf("越界应是权限错误，得到 %v", err)
	}
	if _, err := fs.Stat(context.Background(), "/a/../../etc"); err == nil {
		t.Fatalf("Stat 越界应报错")
	}
	if err := fs.RemoveAll(context.Background(), "/../x"); err == nil {
		t.Fatalf("RemoveAll 越界应报错")
	}
	if _, err := fs.OpenFile(context.Background(), "/..", os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		t.Fatalf("OpenFile 越界应报错")
	}
	// 根目录不可删
	if err := fs.RemoveAll(context.Background(), "/"); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("删除根应权限错误，得到 %v", err)
	}
}

func TestStatAndDirListing(t *testing.T) {
	remote := newFake()
	remote.files["a.txt"] = []byte("hello")
	remote.dirs["sub"] = true
	srv := newServer(remote, AccessReadOnly)
	defer srv.Close()

	fs := New(withSnapshot(remote), AccessReadOnly)
	info, err := fs.Stat(context.Background(), "/a.txt")
	if err != nil {
		t.Fatalf("Stat 文件失败：%v", err)
	}
	if info.IsDir() || info.Size() != 5 {
		t.Fatalf("Stat 文件结果不对：dir=%v size=%d", info.IsDir(), info.Size())
	}
	dirInfo, err := fs.Stat(context.Background(), "/sub")
	if err != nil || !dirInfo.IsDir() {
		t.Fatalf("Stat 目录应成功且是目录：err=%v", err)
	}
	if _, err := fs.Stat(context.Background(), "/missing.txt"); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("不存在的文件应 ErrNotExist，得到 %v", err)
	}

	f, err := fs.OpenFile(context.Background(), "/", os.O_RDONLY, 0)
	if err != nil {
		t.Fatalf("打开根目录失败：%v", err)
	}
	defer f.Close()
	ents, err := f.Readdir(0)
	if err != nil {
		t.Fatalf("Readdir 失败：%v", err)
	}
	names := make([]string, 0, len(ents))
	for _, e := range ents {
		names = append(names, e.Name())
	}
	if strings.Join(names, ",") != "a.txt,sub" {
		t.Fatalf("根目录条目应为 a.txt,sub，得到 %v", names)
	}

	// PROPFIND 深度 1 能列出两个条目
	resp := do(t, srv, "PROPFIND", "/tok/", "", map[string]string{"Depth": "1"})
	if resp.StatusCode != http.StatusMultiStatus {
		t.Fatalf("PROPFIND 应 207，得到 %d", resp.StatusCode)
	}
	resp.Body.Close()
}

// 远端某个子目录权限拒绝时，PROPFIND Depth:1 不应整棵树失败：
// 207 仍返回、正常条目仍在、响应体里不出现 500（x/net/webdav 会 SkipDir 跳过错项）。
func TestPropfindSkipsPermissionDeniedChild(t *testing.T) {
	cases := []struct {
		name string
		err  error
	}{
		{"windows-access-denied", errors.New("读目录 E:\\System Volume Information 失败：Access is denied.")},
		{"ops-denied-key", fmt.Errorf("%w：对方设备（Windows）的操作权限为禁止", shared.ErrPermissionDenied)},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			remote := newFake()
			remote.files["a.txt"] = []byte("hello")
			remote.dirs["System Volume Information"] = true
			remote.deny["System Volume Information"] = c.err
			srv := newServer(remote, AccessReadOnly)
			defer srv.Close()

			resp := do(t, srv, "PROPFIND", "/tok/", "", map[string]string{"Depth": "1"})
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatalf("读响应体失败：%v", err)
			}
			if resp.StatusCode != http.StatusMultiStatus {
				t.Fatalf("PROPFIND 应 207，得到 %d；body=%s", resp.StatusCode, body)
			}
			if strings.Contains(string(body), "Internal Server Error") || strings.Contains(string(body), "500") {
				t.Fatalf("响应体不应含 500：%s", body)
			}
			if !strings.Contains(string(body), "a.txt") {
				t.Fatalf("正常条目 a.txt 应在 propstat 里：%s", body)
			}
		})
	}
}

// withSnapshot 让 FS 直接用成交量；这里只是换个构造姿势，保持签名一致。
func withSnapshot(r *fakeRemote) Remote { return r }

func ctx() context.Context { return context.Background() }

func readOne(_ context.Context, srv *httptest.Server, p string) ([]byte, bool) {
	resp, err := http.Get(srv.URL + p)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	buf := make([]byte, 8)
	n, _ := resp.Body.Read(buf)
	return buf[:n], true
}
