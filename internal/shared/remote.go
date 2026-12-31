package shared

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/chanio"
	"github.com/klphp/lanlink/internal/pair"
)

// 通道操作名（走 internal/pair 的可信通道，一行 JSON 请求 / 一行响应）。
const (
	OpList   = "share.list"
	OpRead   = "share.read"
	OpWrite  = "share.write"
	OpDelete = "share.delete"
	// OpSetAccess 改某个共享目录的权限档位（只改已有条目，不增不删）。
	OpSetAccess = "share.setAccess"
)

// 单块大小：通道单行上限是 pair.maxLineBytes（32MB），每块 32KB，base64 后约 43KB。
const (
	defaultChunk = chanio.ChunkSize
	maxChunk     = chanio.ChunkSize
	// maxUploadBytes 单次共享写入的上限，防止误传巨型文件把磁盘写满。
	maxUploadBytes = 256 << 20
)

// 分块阶段名。
const (
	PhaseBegin = "begin"
	PhaseList  = "list"
	PhaseChunk = "chunk"
	PhaseEnd   = "end"
	PhaseAbort = "abort"
)

// FileEntry 共享目录内的一条目录项。
type FileEntry struct {
	Name    string    `json:"name"`
	IsDir   bool      `json:"isDir"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
}

// payload 通道请求负载（一个结构体覆盖四个操作，按 phase 区分阶段）。
type payload struct {
	Phase  string `json:"phase,omitempty"`
	Root   string `json:"root,omitempty"` // 共享目录（~/ 开头写法，指向私有共享条目）
	Path   string `json:"path,omitempty"` // 共享根内的相对路径
	ID     string `json:"id,omitempty"`   // 写入会话 id
	Offset int64  `json:"offset,omitempty"`
	Limit  int64  `json:"limit,omitempty"`
	Size   int64  `json:"size,omitempty"`
	Data   string `json:"data,omitempty"` // base64
	// Access 仅 OpSetAccess 用：要改成哪一档（ro / rw / modify）。
	Access string `json:"access,omitempty"`
}

// readBeginReply / readChunkReply / writeEndReply 各阶段响应。
type listReply struct {
	Entries []FileEntry `json:"entries"`
}

type readBeginReply struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

type readChunkReply struct {
	Offset int64  `json:"offset"`
	Size   int64  `json:"size"`
	EOF    bool   `json:"eof"`
	Data   string `json:"data,omitempty"`
}

type writeEndReply struct {
	Root   string `json:"root"`
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	Sha256 string `json:"sha256"`
}

type deleteReply struct {
	Removed string `json:"removed"`
}

// upload 一次分块写入的会话状态。
type upload struct {
	root     string
	rel      string
	target   string
	tmp      string
	f        *os.File
	written  int64
	declared int64
	hash     string

	hasher interface {
		io.Writer
		Sum([]byte) []byte
	}
}

// Service 本机共享目录的对外服务：读写都只限共享根之内，按条目权限判定。
//
// 权限矩阵：
//
//	ro     列目录、读文件
//	rw     ro + 写文件（新建 / 覆盖同名）
//	modify rw + 删除、建子目录
//
// 本机「操作权限 = 禁止」时所有远端请求一律拒绝（err.shared.permissionDenied，
// 文案带本机设备名）；不静默成功。
type Service struct {
	store      *Store
	opPerm     func() string
	name       func() string
	configMode func() string
	log        *slog.Logger

	mu      sync.Mutex
	uploads map[string]*upload
}

// ServiceOptions 服务构造参数。
type ServiceOptions struct {
	// OpPerm 读本机「操作权限」（allow / deny）；为空视为 allow。
	OpPerm func() string
	// Name 本机设备名（拒绝文案里点名用）。
	Name func() string
	// ConfigMode 读本机「配置修改权限」（local / follow）；为空视为 follow。
	// 只有 share.setAccess 用它做第二道门：改共享目录权限属于改配置。
	ConfigMode func() string
	Logger     *slog.Logger
}

// NewService 构造共享目录服务。
func NewService(store *Store, opts ServiceOptions) *Service {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{
		store:      store,
		opPerm:     opts.OpPerm,
		name:       opts.Name,
		configMode: opts.ConfigMode,
		log:        log,
		uploads:    map[string]*upload{},
	}
}

// Register 把四个共享操作挂到配对通道服务端上。
func (s *Service) Register(srv *pair.Server) {
	if srv == nil || s == nil {
		return
	}
	srv.Handle(OpList, s.handleList)
	srv.Handle(OpRead, s.handleRead)
	srv.Handle(OpWrite, s.handleWrite)
	srv.Handle(OpDelete, s.handleDelete)
	srv.Handle(OpSetAccess, s.handleSetAccess)
}

// inbound 本机操作权限是否允许远端共享请求；不允许时记 warn 并返回带设备名的原因。
func (s *Service) inbound(op string) error {
	if s.opPerm != nil && s.opPerm() == "deny" {
		name := ""
		if s.name != nil {
			name = s.name()
		}
		if name == "" {
			name = "本机"
		}
		s.log.Warn("本机操作权限为禁止，拒绝远端共享目录请求", "op", op, "err", ErrPermissionDenied.Error())
		return fmt.Errorf("%w：对方设备（%s）的操作权限为禁止", ErrPermissionDenied, name)
	}
	return nil
}

// lookupRoot 取共享条目（必须在共享列表里）。
func (s *Service) lookupRoot(root string) (Entry, error) {
	e, err := s.store.Lookup(root)
	if err != nil {
		return Entry{}, err
	}
	return e, nil
}

// need 检查条目的权限是否够这次操作。
func need(e Entry, lvl int, op string) error {
	if accessLevel(e.Access) < lvl {
		return fmt.Errorf("%w：目录 %s 的权限是 %s，不允许%s", ErrAccessDenied, e.Path, e.Access, op)
	}
	return nil
}

// ListDirs 本机共享目录列表（路径 + 权限）。
func (s *Service) ListDirs() ([]Entry, error) {
	return s.store.List()
}

// ListDir 列共享根内的相对目录（空串 = 根）。所有权限都允许列目录。
func (s *Service) ListDir(root, rel string) ([]FileEntry, error) {
	e, err := s.lookupRoot(root)
	if err != nil {
		return nil, err
	}
	if err := need(e, 1, "列目录"); err != nil {
		return nil, err
	}
	if strings.TrimSpace(rel) == "" {
		rel = "."
	}
	abs, err := s.store.resolve(e, rel)
	if err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w：目录 %s 不存在", ErrNotShared, path.Join(e.Path, rel))
		}
		return nil, fmt.Errorf("读目录 %s 失败：%w", path.Join(e.Path, rel), err)
	}
	out := make([]FileEntry, 0, len(ents))
	for _, de := range ents {
		info, ierr := de.Info()
		if ierr != nil {
			continue
		}
		out = append(out, FileEntry{Name: de.Name(), IsDir: de.IsDir(), Size: info.Size(), ModTime: info.ModTime().UTC()})
	}
	return out, nil
}

// ReadChunk 读共享根内文件从 offset 起的一小段（最多 maxChunk 字节）。
// 返回数据、文件总大小、是否读到结尾。
func (s *Service) ReadChunk(root, rel string, offset, limit int64) ([]byte, int64, bool, error) {
	e, err := s.lookupRoot(root)
	if err != nil {
		return nil, 0, false, err
	}
	if err := need(e, 1, "读文件"); err != nil {
		return nil, 0, false, err
	}
	abs, err := s.store.resolve(e, rel)
	if err != nil {
		return nil, 0, false, err
	}
	f, err := os.Open(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, false, fmt.Errorf("%w：文件 %s 不存在", ErrNotShared, path.Join(e.Path, rel))
		}
		return nil, 0, false, fmt.Errorf("打开文件失败：%w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, false, fmt.Errorf("读文件信息失败：%w", err)
	}
	if info.IsDir() {
		return nil, 0, false, fmt.Errorf("%w：%s 是目录，不能读文件", ErrBadRequest, path.Join(e.Path, rel))
	}
	if offset < 0 {
		return nil, info.Size(), false, fmt.Errorf("%w：offset 不能是负数", ErrBadRequest)
	}
	if offset >= info.Size() {
		return []byte{}, info.Size(), true, nil
	}
	if limit <= 0 || limit > maxChunk {
		limit = defaultChunk
	}
	buf := make([]byte, limit)
	n, rerr := f.ReadAt(buf, offset)
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, info.Size(), false, fmt.Errorf("读文件失败：%w", rerr)
	}
	buf = buf[:n]
	return buf, info.Size(), offset+int64(n) >= info.Size(), nil
}

// writeFileAtomic 同目录写临时文件 → fsync → close → rename，任何一步失败
// 都删掉临时文件；权限 0600。
func writeFileAtomic(target string, data []byte) error {
	dir := filepath.Dir(target)
	tmp := filepath.Join(dir, ".lanlink-"+filepath.Base(target)+".tmp")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("创建临时文件失败：%w", err)
	}
	fail := func(step string, cause error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("%s失败：%w", step, cause)
	}
	if _, err := f.Write(data); err != nil {
		return fail("写临时文件", err)
	}
	if err := f.Sync(); err != nil {
		return fail("临时文件落盘", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("关闭临时文件失败：%w", err)
	}
	if err := os.Rename(tmp, target); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("替换目标文件失败：%w", err)
	}
	return nil
}

// WriteFile 把 data 原子写入共享根内的文件（新建或覆盖同名）。权限至少 rw；
// 中间目录不存在时只有 modify 允许新建。
func (s *Service) WriteFile(root, rel string, data []byte) (string, error) {
	e, err := s.lookupRoot(root)
	if err != nil {
		return "", err
	}
	if err := need(e, 2, "写文件"); err != nil {
		return "", err
	}
	if strings.TrimSpace(rel) == "" {
		return "", fmt.Errorf("%w：写入路径不能为空", ErrBadRequest)
	}
	abs, err := s.store.resolve(e, rel)
	if err != nil {
		return "", err
	}
	dir := filepath.Dir(abs)
	if _, serr := os.Stat(dir); serr != nil {
		if !errors.Is(serr, os.ErrNotExist) {
			return "", fmt.Errorf("检查目标目录失败：%w", serr)
		}
		if accessLevel(e.Access) < 3 {
			return "", fmt.Errorf("%w：目录 %s 的权限是 %s，不能新建子目录", ErrAccessDenied, e.Path, e.Access)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", fmt.Errorf("创建子目录失败：%w", err)
		}
	}
	if info, serr := os.Stat(abs); serr == nil && info.IsDir() {
		return "", fmt.Errorf("%w：%s 是目录，不能当文件写", ErrBadRequest, path.Join(e.Path, rel))
	}
	if err := writeFileAtomic(abs, data); err != nil {
		return "", err
	}
	return filepath.ToSlash(abs), nil
}

// Remove 删除共享根内的文件（或空目录）。只有 modify 权限允许。
func (s *Service) Remove(root, rel string) error {
	e, err := s.lookupRoot(root)
	if err != nil {
		return err
	}
	if err := need(e, 3, "删除"); err != nil {
		return err
	}
	if strings.TrimSpace(rel) == "" || rel == "." {
		return fmt.Errorf("%w：不能删除共享根目录本身", ErrBadRequest)
	}
	abs, err := s.store.resolve(e, rel)
	if err != nil {
		return err
	}
	if info, serr := os.Lstat(abs); serr != nil {
		if errors.Is(serr, os.ErrNotExist) {
			return fmt.Errorf("%w：%s 不存在", ErrNotShared, path.Join(e.Path, rel))
		}
		return fmt.Errorf("查看目标失败：%w", serr)
	} else if info.IsDir() {
		if err := os.Remove(abs); err != nil {
			return fmt.Errorf("%w：目录 %s 不能删（非空或没有权限）：%v", ErrAccessDenied, path.Join(e.Path, rel), err)
		}
		return nil
	}
	if err := os.Remove(abs); err != nil {
		return fmt.Errorf("删除 %s 失败：%w", path.Join(e.Path, rel), err)
	}
	return nil
}

// ErrConfigNotFollow 本机配置修改权限不是「跟随」：不接受远端改共享目录权限。
// 键名与 settings 远程设置同一把门保持一致（err.settings.notFollow）。
var ErrConfigNotFollow = errors.New("err.settings.notFollow")

// ── 通道处理函数 ──

// inboundConfig 改配置类共享操作的第二道门：本机配置修改权限必须是「跟随」。
// 与 settings 远程设置同一口径（err.settings.notFollow）。
func (s *Service) inboundConfig(op string) error {
	if s.configMode == nil {
		return nil
	}
	if s.configMode() != "follow" {
		s.log.Warn("本机配置修改权限为自主，拒绝远端改共享目录权限", "op", op, "err", ErrConfigNotFollow.Error())
		return ErrConfigNotFollow
	}
	return nil
}

// handleSetAccess 改一个已有共享目录的权限档位（ro / rw / modify）。
// 两道门：操作权限允许 + 配置修改权限跟随；不增删目录、不动文件。
func (s *Service) handleSetAccess(_ context.Context, body json.RawMessage) (any, error) {
	if err := s.inbound(OpSetAccess); err != nil {
		return nil, err
	}
	if err := s.inboundConfig(OpSetAccess); err != nil {
		return nil, err
	}
	var p payload
	if len(body) > 0 {
		if err := json.Unmarshal(body, &p); err != nil {
			return nil, fmt.Errorf("%w：%v", ErrBadRequest, err)
		}
	}
	if strings.TrimSpace(p.Root) == "" {
		return nil, fmt.Errorf("%w：缺少共享目录路径", ErrBadRequest)
	}
	if err := s.store.SetAccess(p.Root, p.Access); err != nil {
		return nil, err
	}
	s.log.Info("共享目录权限已修改", "root", p.Root, "access", p.Access)
	e, err := s.store.Lookup(p.Root)
	if err != nil {
		return nil, err
	}
	return e, nil
}

func (s *Service) handleList(_ context.Context, _ json.RawMessage) (any, error) {
	if err := s.inbound(OpList); err != nil {
		return nil, err
	}
	return s.store.List()
}

func (s *Service) handleRead(_ context.Context, body json.RawMessage) (any, error) {
	if err := s.inbound(OpRead); err != nil {
		return nil, err
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadRequest, err)
	}
	switch p.Phase {
	case PhaseList:
		ents, err := s.ListDir(p.Root, p.Path)
		if err != nil {
			return nil, err
		}
		return listReply{Entries: ents}, nil
	case PhaseBegin:
		e, err := s.lookupRoot(p.Root)
		if err != nil {
			return nil, err
		}
		if err := need(e, 1, "读文件"); err != nil {
			return nil, err
		}
		abs, err := s.store.resolve(e, p.Path)
		if err != nil {
			return nil, err
		}
		info, err := os.Stat(abs)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil, fmt.Errorf("%w：文件 %s 不存在", ErrNotShared, path.Join(e.Path, p.Path))
			}
			return nil, fmt.Errorf("读文件信息失败：%w", err)
		}
		if info.IsDir() {
			return nil, fmt.Errorf("%w：%s 是目录，不能读文件", ErrBadRequest, path.Join(e.Path, p.Path))
		}
		return readBeginReply{Name: info.Name(), Size: info.Size()}, nil
	case PhaseChunk:
		buf, size, eof, err := s.ReadChunk(p.Root, p.Path, p.Offset, p.Limit)
		if err != nil {
			return nil, err
		}
		return readChunkReply{
			Offset: p.Offset, Size: size, EOF: eof,
			Data: chanio.EncodeChunk(buf),
		}, nil
	default:
		return nil, fmt.Errorf("%w：未知 phase %q", ErrBadRequest, p.Phase)
	}
}

func (s *Service) handleWrite(_ context.Context, body json.RawMessage) (any, error) {
	if err := s.inbound(OpWrite); err != nil {
		return nil, err
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadRequest, err)
	}
	switch p.Phase {
	case PhaseBegin:
		return s.writeBegin(p)
	case PhaseChunk:
		return s.writeChunk(p)
	case PhaseEnd:
		return s.writeEnd(p)
	case PhaseAbort:
		s.writeAbort(p.ID)
		return map[string]any{"aborted": true}, nil
	default:
		return nil, fmt.Errorf("%w：未知 phase %q", ErrBadRequest, p.Phase)
	}
}

func (s *Service) writeBegin(p payload) (any, error) {
	if strings.TrimSpace(p.Path) == "" {
		return nil, fmt.Errorf("%w：写入路径不能为空", ErrBadRequest)
	}
	if p.Size < 0 || p.Size > maxUploadBytes {
		return nil, fmt.Errorf("%w：大小 %d 超过上限 %d", ErrBadRequest, p.Size, int64(maxUploadBytes))
	}
	id := strings.TrimSpace(p.ID)
	if id == "" {
		return nil, fmt.Errorf("%w：缺少写入会话 id", ErrBadRequest)
	}
	e, err := s.lookupRoot(p.Root)
	if err != nil {
		return nil, err
	}
	if err := need(e, 2, "写文件"); err != nil {
		return nil, err
	}
	abs, err := s.store.resolve(e, p.Path)
	if err != nil {
		return nil, err
	}
	dir := filepath.Dir(abs)
	if _, serr := os.Stat(dir); serr != nil {
		if !errors.Is(serr, os.ErrNotExist) {
			return nil, fmt.Errorf("检查目标目录失败：%w", serr)
		}
		if accessLevel(e.Access) < 3 {
			return nil, fmt.Errorf("%w：目录 %s 的权限是 %s，不能新建子目录", ErrAccessDenied, e.Path, e.Access)
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("创建子目录失败：%w", err)
		}
	}
	if info, serr := os.Stat(abs); serr == nil && info.IsDir() {
		return nil, fmt.Errorf("%w：%s 是目录，不能当文件写", ErrBadRequest, path.Join(e.Path, p.Path))
	}
	tmp := filepath.Join(dir, ".lanlink-upload-"+id+".part")
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("创建临时文件失败：%w", err)
	}
	u := &upload{root: e.Path, rel: p.Path, target: abs, tmp: tmp, f: f, declared: p.Size, hasher: sha256.New()}
	s.mu.Lock()
	if old, ok := s.uploads[id]; ok {
		// 同一 id 重来：先关掉旧会话的临时文件。
		old.f.Close()
		os.Remove(old.tmp)
	}
	s.uploads[id] = u
	s.mu.Unlock()
	return map[string]any{"id": id}, nil
}

func (s *Service) writeChunk(p payload) (any, error) {
	s.mu.Lock()
	u, ok := s.uploads[p.ID]
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w：写入会话 %s 不存在（可能已超时取消）", ErrBadRequest, p.ID)
	}
	raw, err := chanio.DecodeChunk(p.Data)
	if err != nil {
		return nil, fmt.Errorf("%w：data 不是合法 base64", ErrBadRequest)
	}
	if u.written+int64(len(raw)) > u.declared {
		return nil, fmt.Errorf("%w：写入超过声明的大小 %d", ErrBadRequest, u.declared)
	}
	n, werr := u.f.Write(raw)
	if werr != nil {
		s.writeAbort(p.ID)
		return nil, fmt.Errorf("写临时文件失败：%w", werr)
	}
	u.written += int64(n)
	u.hasher.Write(raw[:n])
	return map[string]any{"received": u.written}, nil
}

func (s *Service) writeEnd(p payload) (any, error) {
	s.mu.Lock()
	u, ok := s.uploads[p.ID]
	if ok {
		delete(s.uploads, p.ID)
	}
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w：写入会话 %s 不存在", ErrBadRequest, p.ID)
	}
	if u.written != u.declared {
		u.f.Close()
		os.Remove(u.tmp)
		return nil, fmt.Errorf("%w：声明 %d 字节，只收到 %d 字节", ErrBadRequest, u.declared, u.written)
	}
	if err := u.f.Sync(); err != nil {
		u.f.Close()
		os.Remove(u.tmp)
		return nil, fmt.Errorf("临时文件落盘失败：%w", err)
	}
	if err := u.f.Close(); err != nil {
		os.Remove(u.tmp)
		return nil, fmt.Errorf("关闭临时文件失败：%w", err)
	}
	// 内容校验（客户端若给了 sha256）：不符就删掉临时文件，不覆盖目标。
	if p.Data != "" {
		want := strings.ToLower(strings.TrimSpace(p.Data))
		got := hex.EncodeToString(u.hasher.Sum(nil))
		if want != got {
			os.Remove(u.tmp)
			return nil, fmt.Errorf("%w：sha256 不符（声明 %s，实际 %s），目标文件未改动", ErrBadRequest, want, got)
		}
	}
	if err := os.Rename(u.tmp, u.target); err != nil {
		os.Remove(u.tmp)
		return nil, fmt.Errorf("替换目标文件失败：%w", err)
	}
	return writeEndReply{
		Root: u.root, Path: u.rel, Size: u.written,
		Sha256: hex.EncodeToString(u.hasher.Sum(nil)),
	}, nil
}

func (s *Service) writeAbort(id string) {
	s.mu.Lock()
	u, ok := s.uploads[id]
	if ok {
		delete(s.uploads, id)
	}
	s.mu.Unlock()
	if ok {
		u.f.Close()
		os.Remove(u.tmp)
	}
}

func (s *Service) handleDelete(_ context.Context, body json.RawMessage) (any, error) {
	if err := s.inbound(OpDelete); err != nil {
		return nil, err
	}
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadRequest, err)
	}
	if err := s.Remove(p.Root, p.Path); err != nil {
		return nil, err
	}
	return deleteReply{Removed: p.Path}, nil
}

// ── 发起方客户端 ──

// Pusher 发一条通道请求的最小接口；默认实现走 pair.Call，测试可注入假实现。
type Pusher interface {
	Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error)
}

type pairPusher struct{ ident *pair.Identity }

func (p pairPusher) Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error) {
	return pair.Call(ctx, peer.Addr, p.ident, peer, req)
}

// Client 共享目录的发起方：对已配对设备调 share.* 操作。
type Client struct {
	ident  *pair.Identity
	pusher Pusher
}

// NewClient 构造发起方（走本机身份经可信通道调用）。
func NewClient(ident *pair.Identity) *Client {
	return &Client{ident: ident, pusher: pairPusher{ident: ident}}
}

// SetPusher 注入自定义 Pusher（测试用）。
func (c *Client) SetPusher(p Pusher) { c.pusher = p }

func (c *Client) call(ctx context.Context, peer pair.Peer, op string, in any, out any) error {
	if c.pusher == nil {
		return errors.New("共享目录客户端尚未就绪")
	}
	var body json.RawMessage
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return fmt.Errorf("序列化请求失败：%w", err)
		}
		body = b
	}
	resp, err := c.pusher.Call(ctx, peer, pair.Request{Op: op, Body: body})
	if err != nil {
		return err
	}
	if out != nil && len(resp.Body) > 0 {
		if err := json.Unmarshal(resp.Body, out); err != nil {
			return fmt.Errorf("解析响应失败：%w", err)
		}
	}
	return nil
}

// List 列出对端共享目录与权限。
func (c *Client) List(ctx context.Context, peer pair.Peer) ([]Entry, error) {
	var out []Entry
	if err := c.call(ctx, peer, OpList, nil, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// ListDir 列对端某个共享根内的目录（rel 为空 = 根）。
func (c *Client) ListDir(ctx context.Context, peer pair.Peer, root, rel string) ([]FileEntry, error) {
	var out listReply
	if err := c.call(ctx, peer, OpRead, payload{Phase: PhaseList, Root: root, Path: rel}, &out); err != nil {
		return nil, err
	}
	return out.Entries, nil
}

// ReadBegin 取对端共享文件的名字与大小。
func (c *Client) ReadBegin(ctx context.Context, peer pair.Peer, root, rel string) (readBeginReply, error) {
	var out readBeginReply
	err := c.call(ctx, peer, OpRead, payload{Phase: PhaseBegin, Root: root, Path: rel}, &out)
	return out, err
}

// ReadFile 分块读回对端共享根内的整个文件。
func (c *Client) ReadFile(ctx context.Context, peer pair.Peer, root, rel string) ([]byte, error) {
	if _, err := c.ReadBegin(ctx, peer, root, rel); err != nil {
		return nil, err
	}
	var buf []byte
	var off int64
	for {
		var r readChunkReply
		if err := c.call(ctx, peer, OpRead, payload{Phase: PhaseChunk, Root: root, Path: rel, Offset: off, Limit: maxChunk}, &r); err != nil {
			return nil, err
		}
		chunk, err := chanio.DecodeChunk(r.Data)
		if err != nil {
			return nil, fmt.Errorf("响应里的 data 不是合法 base64：%w", err)
		}
		buf = append(buf, chunk...)
		off = r.Offset + int64(len(chunk))
		if r.EOF || len(chunk) == 0 {
			break
		}
	}
	return buf, nil
}

// WriteFile 把 data 分块写到对端共享根内的文件（原子替换）。
func (c *Client) WriteFile(ctx context.Context, peer pair.Peer, root, rel, id string, data []byte) (writeEndReply, error) {
	var out writeEndReply
	sum := sha256.Sum256(data)
	if err := c.call(ctx, peer, OpWrite, payload{Phase: PhaseBegin, Root: root, Path: rel, ID: id, Size: int64(len(data))}, nil); err != nil {
		return out, err
	}
	for off := 0; off < len(data); off += maxChunk {
		end := off + maxChunk
		if end > len(data) {
			end = len(data)
		}
		if err := c.call(ctx, peer, OpWrite, payload{
			Phase: PhaseChunk, ID: id, Data: chanio.EncodeChunk(data[off:end]),
		}, nil); err != nil {
			_ = c.call(ctx, peer, OpWrite, payload{Phase: PhaseAbort, ID: id}, nil)
			return out, err
		}
	}
	if err := c.call(ctx, peer, OpWrite, payload{Phase: PhaseEnd, ID: id, Data: hex.EncodeToString(sum[:])}, &out); err != nil {
		return out, err
	}
	return out, nil
}

// SetAccess 让对端改某个已有共享目录的权限档位（ro / rw / modify）。
func (c *Client) SetAccess(ctx context.Context, peer pair.Peer, root, access string) error {
	return c.call(ctx, peer, OpSetAccess, payload{Root: root, Access: access}, nil)
}

// Remove 让对端删掉共享根内的文件（对端只有 modify 权限才允许）。
func (c *Client) Remove(ctx context.Context, peer pair.Peer, root, rel string) error {
	return c.call(ctx, peer, OpDelete, payload{Root: root, Path: rel}, nil)
}
