// Package clipboard 剪贴板历史后端：条目队列、上限淘汰与锁定保留、JSON 原子落盘，
// 以及经 internal/pair 的可信通道在已配对设备之间同步。
//
// 规则：
//   - 队列上限默认 99 条（settings.clipboardLimit），超出时淘汰最旧的未锁定条目；
//     锁定条目不参与淘汰、也不占这 99 个名额。
//   - 所有已配对设备可见；锁定 / 删除 / 清空只有本机能做，远端发来的删除请求忽略。
//   - 对端「操作权限 = 禁止」时拒收远端同步请求，并留一条 warn。
//   - 落盘：配置目录下的 clipboard.json，目录 0700、文件 0600，
//     tmp → fsync → rename 原子写；文件损坏时报错、不覆盖原文件。
//   - 相同 hash 的条目只留一条（连续复制同一内容不刷屏）。
package clipboard

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// 条目类型。
const (
	KindText  = "text"
	KindImage = "image"
)

// 默认上限与文件权限。
const (
	DefaultLimit = 99
	dirPerm      = 0o700
	filePerm     = 0o600
	tmpSuffix    = ".tmp"
	appDir       = "lanlink"
	clipFile     = "clipboard.json"
)

// 远端操作被拒的原因（对外错误文本走 err.<域>.<名字> 的键名）。
var (
	// ErrDenied 本机操作权限为禁止，拒收远端同步请求。
	ErrDenied = errors.New("err.clipboard.permissionDenied")
	// ErrRemoteDeleteIgnored 远端发来的删除请求被忽略：删除只有本机可做。
	ErrRemoteDeleteIgnored = errors.New("err.clipboard.remoteDeleteIgnored")
	// ErrNotFound 指定 id 的条目不存在。
	ErrNotFound = errors.New("err.clipboard.notFound")
)

// Entry 一条剪贴板历史。
type Entry struct {
	ID           string    `json:"id"`
	Kind         string    `json:"kind"` // text / image
	Hash         string    `json:"hash"` // 内容 SHA-256（十六进制）
	Size         int       `json:"size"`
	CreatedAt    time.Time `json:"createdAt"`
	Locked       bool      `json:"locked"`
	SourceDevice string    `json:"sourceDevice"`
	// Text 文本内容（kind=text 时有值）。
	Text string `json:"text,omitempty"`
	// Data 图片字节（kind=image 时有值，JSON 里是 base64）。
	Data []byte `json:"data,omitempty"`
}

// clone 深拷贝，避免调用方改到内部切片。
func (e Entry) clone() Entry {
	out := e
	if e.Data != nil {
		out.Data = append([]byte(nil), e.Data...)
	}
	return out
}

// HashContent 内容哈希：SHA-256 十六进制。
func HashContent(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// fileDoc clipboard.json 的磁盘结构。
type fileDoc struct {
	Version int     `json:"version"`
	Entries []Entry `json:"entries"`
}

// Store 剪贴板历史存储：单写者、互斥锁，读写都在锁内，对外只返回拷贝。
// 每次修改都原子写盘，写盘成功后才更新内存。
type Store struct {
	mu      sync.Mutex
	path    string
	limit   int
	entries []Entry // 从旧到新
	corrupt error   // 非空表示磁盘文件已损坏：拒绝一切写入，避免覆盖用户文件

	now    func() time.Time
	newID  func() string
	opPerm func() string
	log    *slog.Logger
}

// resolveDir 配置目录：留空用 os.UserConfigDir()/lanlink。
func resolveDir(dir string) (string, error) {
	if strings.TrimSpace(dir) != "" {
		return dir, nil
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("拿不到用户配置目录：%w", err)
	}
	return filepath.Join(base, appDir), nil
}

func normalizeLimit(n int) int {
	if n <= 0 {
		return DefaultLimit
	}
	return n
}

// New 打开剪贴板历史。文件不存在 = 空队列、不报错、不写盘。
// 文件存在但损坏时返回错误且不覆盖原文件；返回的 *Store 仍可查询，写入会被拒绝。
func New(dir string, limit int) (*Store, error) {
	dir, err := resolveDir(dir)
	if err != nil {
		return nil, err
	}
	s := &Store{
		path:   filepath.Join(dir, clipFile),
		limit:  normalizeLimit(limit),
		now:    time.Now,
		newID:  newUUID,
		log:    slog.Default(),
		opPerm: func() string { return "allow" },
	}

	raw, err := os.ReadFile(s.path)
	switch {
	case err == nil:
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	default:
		s.corrupt = fmt.Errorf("读取剪贴板历史失败（%s）：%w", s.path, err)
		return s, s.corrupt
	}

	var doc fileDoc
	if err := json.Unmarshal(raw, &doc); err != nil {
		s.corrupt = fmt.Errorf("剪贴板历史损坏（%s）：%v", s.path, err)
		return s, s.corrupt
	}
	for i, e := range doc.Entries {
		if strings.TrimSpace(e.ID) == "" {
			s.corrupt = fmt.Errorf("剪贴板历史损坏（%s）：第 %d 条缺少 id", s.path, i+1)
			return s, s.corrupt
		}
		if e.Kind != KindText && e.Kind != KindImage {
			s.corrupt = fmt.Errorf("剪贴板历史损坏（%s）：第 %d 条的 kind 不合法（%q）", s.path, i+1, e.Kind)
			return s, s.corrupt
		}
		if strings.TrimSpace(e.Hash) == "" {
			s.corrupt = fmt.Errorf("剪贴板历史损坏（%s）：第 %d 条缺少 hash", s.path, i+1)
			return s, s.corrupt
		}
		s.entries = append(s.entries, e)
	}
	return s, nil
}

// Path 落盘文件路径。
func (s *Store) Path() string { return s.path }

// SetLogger 设置日志器（nil 恢复默认）。
func (s *Store) SetLogger(l *slog.Logger) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l == nil {
		l = slog.Default()
	}
	s.log = l
}

// SetClock 注入时钟（测试用）。
func (s *Store) SetClock(fn func() time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		fn = time.Now
	}
	s.now = fn
}

// SetIDGen 注入条目 ID 生成器（测试用）。
func (s *Store) SetIDGen(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		fn = newUUID
	}
	s.newID = fn
}

// SetOpPermission 注入本机操作权限读取函数（返回值 "allow" / "deny"）：
// 远端同步请求据此拒收。nil 恢复默认（允许）。
func (s *Store) SetOpPermission(fn func() string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if fn == nil {
		fn = func() string { return "allow" }
	}
	s.opPerm = fn
}

// Limit 当前上限。
func (s *Store) Limit() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.limit
}

// SetLimit 调整上限并立即按新上限淘汰（锁定条目不参与、不占名额）。
func (s *Store) SetLimit(n int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.limit = normalizeLimit(n)
	next := s.evictLocked(s.cloneLocked(), s.limit)
	return s.commitLocked(next)
}

// entryMeta 条目的轻量元信息：对账只需要 hash / 大小 / 顺序，不碰 Data、Text
// 这些大字段（现场 99 条里 1 条 13MB 图片，全表深拷贝一次就是 26MB 分配）。
type entryMeta struct {
	ID   string
	Hash string
	Size int // 内容字节数（图片取 Data 长度、文本取 Text 长度）
}

// meta 返回从旧到新的条目元信息（不复制内容）。
func (s *Store) meta() []entryMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]entryMeta, 0, len(s.entries))
	for _, e := range s.entries {
		n := e.Size
		if l := len(e.Data) + len(e.Text); l > n {
			n = l
		}
		out = append(out, entryMeta{ID: e.ID, Hash: e.Hash, Size: n})
	}
	return out
}

// hashList 条目 hash 列表（最新在前），不含内容。
func (s *Store) hashList() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]string, 0, len(s.entries))
	for i := len(s.entries) - 1; i >= 0; i-- {
		out = append(out, s.entries[i].Hash)
	}
	return out
}

// List 列出全部条目，最新的在前。返回拷贝。
func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, 0, len(s.entries))
	for i := len(s.entries) - 1; i >= 0; i-- {
		out = append(out, s.entries[i].clone())
	}
	return out
}

// Get 按 id 取一条（拷贝）。
func (s *Store) Get(id string) (Entry, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.ID == id {
			return e.clone(), true
		}
	}
	return Entry{}, false
}

// Count 条目总数与已锁定数（锁定条目不占 99 名额）。
func (s *Store) Count() (total, locked int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, e := range s.entries {
		if e.Locked {
			locked++
		}
	}
	return len(s.entries), locked
}

// Add 本机新增一条（内容由调用方从系统剪贴板读出）。
// 相同 hash 已存在时不新增，返回已有条目且 added=false。
func (s *Store) Add(kind string, content []byte, sourceDevice string) (Entry, bool, error) {
	hash := HashContent(content)
	e := Entry{
		ID:           s.nextID(),
		Kind:         kind,
		Hash:         hash,
		Size:         len(content),
		CreatedAt:    time.Now().UTC(),
		SourceDevice: sourceDevice,
	}
	switch kind {
	case KindText:
		e.Text = string(content)
	case KindImage:
		e.Data = append([]byte(nil), content...)
	default:
		return Entry{}, false, fmt.Errorf("剪贴板条目类型不合法：%q（只支持 %s / %s）", kind, KindText, KindImage)
	}
	return s.addEntry(e)
}

// addEntry 去重 + 入队 + 淘汰 + 落盘。
func (s *Store) addEntry(e Entry) (Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corrupt != nil {
		return Entry{}, false, fmt.Errorf("剪贴板历史文件已损坏，拒绝写入（原文件保持原样）：%w", s.corrupt)
	}
	if e.ID == "" {
		e.ID = s.newID()
	}
	if e.Hash == "" {
		if e.Kind == KindText {
			e.Hash = HashContent([]byte(e.Text))
		} else if e.Kind == KindImage {
			e.Hash = HashContent(e.Data)
		}
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = s.now().UTC()
	}
	if e.Size == 0 {
		if e.Kind == KindText {
			e.Size = len(e.Text)
		} else if e.Kind == KindImage {
			e.Size = len(e.Data)
		}
	}
	// 去重：相同 hash 只留一条。
	for _, old := range s.entries {
		if old.Hash == e.Hash {
			return old.clone(), false, nil
		}
	}
	next := append(s.cloneLocked(), e)
	next = s.evictLocked(next, s.limit)
	if err := s.commitLocked(next); err != nil {
		return Entry{}, false, err
	}
	return e.clone(), true, nil
}

// SetLocked 本机锁定 / 解锁一条。
func (s *Store) SetLocked(id string, locked bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corrupt != nil {
		return fmt.Errorf("剪贴板历史文件已损坏，拒绝写入（原文件保持原样）：%w", s.corrupt)
	}
	next := s.cloneLocked()
	found := false
	evicted := false
	for i := range next {
		if next[i].ID == id {
			if next[i].Locked == locked {
				return nil
			}
			next[i].Locked = locked
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w：%s", ErrNotFound, id)
	}
	if !locked {
		// 解锁后未锁定数可能超过上限：按 FIFO 淘汰最旧的未锁定条目。
		if after := s.evictLocked(next, s.limit); len(after) != len(next) {
			next = after
			evicted = true
		}
	}
	if err := s.commitLocked(next); err != nil {
		return err
	}
	if evicted {
		s.log.Info("解锁后超出上限，已淘汰最旧的未锁定条目", "limit", s.limit)
	}
	return nil
}

// Delete 本机删除一条。返回是否真的删了。
func (s *Store) Delete(id string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corrupt != nil {
		return false, fmt.Errorf("剪贴板历史文件已损坏，拒绝写入（原文件保持原样）：%w", s.corrupt)
	}
	next := s.cloneLocked()
	out := next[:0:0]
	removed := false
	for _, e := range next {
		if e.ID == id {
			removed = true
			continue
		}
		out = append(out, e)
	}
	if !removed {
		return false, nil
	}
	if err := s.commitLocked(out); err != nil {
		return false, err
	}
	return true, nil
}

// Clear 清空未锁定条目（锁定条目保留）。返回清掉的条数。
func (s *Store) Clear() (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.corrupt != nil {
		return 0, fmt.Errorf("剪贴板历史文件已损坏，拒绝写入（原文件保持原样）：%w", s.corrupt)
	}
	next := s.cloneLocked()
	kept := make([]Entry, 0, len(next))
	removed := 0
	for _, e := range next {
		if e.Locked {
			kept = append(kept, e)
			continue
		}
		removed++
	}
	if removed == 0 {
		return 0, nil
	}
	if err := s.commitLocked(kept); err != nil {
		return 0, err
	}
	return removed, nil
}

// cloneLocked 拷贝内部队列。调用方须持锁。
func (s *Store) cloneLocked() []Entry {
	out := make([]Entry, len(s.entries))
	for i, e := range s.entries {
		out[i] = e.clone()
	}
	return out
}

// evictLocked 按上限淘汰最旧的未锁定条目；锁定条目不参与、不占名额。
// 返回新切片（不改入参底层数组）。
func (s *Store) evictLocked(in []Entry, limit int) []Entry {
	out := append([]Entry(nil), in...)
	for {
		unlocked := 0
		for _, e := range out {
			if !e.Locked {
				unlocked++
			}
		}
		if unlocked <= limit {
			return out
		}
		for i, e := range out {
			if e.Locked {
				continue
			}
			out = append(out[:i], out[i+1:]...)
			break
		}
	}
}

// commitLocked 原子写盘并更新内存。调用方须持锁（单写者）。
func (s *Store) commitLocked(next []Entry) error {
	raw, err := encodeEntries(next)
	if err != nil {
		return err
	}
	dir := filepath.Dir(s.path)
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return fmt.Errorf("创建配置目录失败：%w", err)
	}
	if err := os.Chmod(dir, dirPerm); err != nil {
		return fmt.Errorf("配置目录权限收紧失败：%w", err)
	}
	if err := writeAtomic(s.path, raw); err != nil {
		return err
	}
	s.entries = next
	return nil
}

func encodeEntries(entries []Entry) ([]byte, error) {
	doc := fileDoc{Version: 1, Entries: entries}
	if doc.Entries == nil {
		doc.Entries = []Entry{}
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化剪贴板历史失败：%w", err)
	}
	return append(raw, '\n'), nil
}

// writeAtomic 同目录写 tmp → fsync → close → chmod → rename；任何一步失败都删掉 tmp。
func writeAtomic(path string, raw []byte) error {
	tmp := path + tmpSuffix
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, filePerm)
	if err != nil {
		return fmt.Errorf("创建临时文件失败：%w", err)
	}
	fail := func(step string, cause error) error {
		f.Close()
		os.Remove(tmp)
		return fmt.Errorf("%s失败：%w", step, cause)
	}
	if _, err := f.Write(raw); err != nil {
		return fail("写临时文件", err)
	}
	if err := f.Sync(); err != nil {
		return fail("临时文件落盘", err)
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("关闭临时文件失败：%w", err)
	}
	if err := os.Chmod(tmp, filePerm); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("临时文件权限设置失败：%w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("替换剪贴板历史文件失败：%w", err)
	}
	// 目录 fsync 把 rename 本身落盘；个别文件系统不支持，失败不影响已成功的 rename。
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// nextID 生成新条目 ID。
func (s *Store) nextID() string {
	s.mu.Lock()
	fn := s.newID
	s.mu.Unlock()
	return fn()
}

// newUUID 生成 UUID v4 字符串。
func newUUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		// 拿不到随机数属于系统级故障：退化成时间戳，至少不空。
		b = [16]byte{}
		return fmt.Sprintf("t-%d", time.Now().UnixNano())
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}
