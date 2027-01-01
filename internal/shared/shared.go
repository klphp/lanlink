// Package shared 本机共享目录：把指定目录按 只读 / 读写 / 可改 三种权限
// 开放给已配对设备。
//
// 落盘规则与 internal/settings 同一套：
//  1. 路径：os.UserConfigDir()/lanlink/shared.json（目录 0700、文件 0600）。
//  2. 原子写：同目录写 shared.json.tmp → Sync → Close → Rename 覆盖；
//     覆盖前先把旧文件拷成 shared.json.bak，写途中出问题还有一份能捡回来。
//  3. 单写者：Store 自带互斥锁，所有修改走 Store 方法；List 返回拷贝。
//  4. 损坏的 JSON 不重置：解析失败绝不把用户文件覆盖成默认值，保留原文件并
//     把带原因的错误返回给调用方（读不懂就不写）。
//  5. 未知字段保留：顶层多出来的键读进来存 extras，写回时原样带上。
//  6. 目录路径接受 ~/ 开头写法（家目录内）或本机绝对路径（家目录外，如
//     Windows 的 E:\shared、macOS 的 /Volumes/...）；~/../ 这种越界写法拒收。
//  7. 增/改/删校验：目录必须存在且是目录、access 必须是三种之一、重复路径报错，
//     错误一律点名是哪个路径 / 哪个字段。
package shared

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Access 取值。代码里别手敲字面量。
const (
	// AccessRO 只读：可列目录、读文件。
	AccessRO = "ro"
	// AccessRW 读写：在只读基础上可写文件（覆盖同名）。
	AccessRW = "rw"
	// AccessModify 可改：在读写基础上可删除、改名、建子目录。
	AccessModify = "modify"
)

// 文件名与目录名。
const (
	appDir    = "lanlink"
	fileName  = "shared.json"
	tmpSuffix = ".tmp"
	bakSuffix = ".bak"
	dirPerm   = 0o700
	filePerm  = 0o600
)

// 错误码：调用方按前缀识别，文案不参与判断。每条都点名出问题的路径 / 字段。
var (
	// ErrCorrupt shared.json 内容损坏或取值不合法（不覆盖原文件）。
	ErrCorrupt = errors.New("err.shared.corrupt")
	// ErrBadPath 目录路径不合法（空、既不是 ~/ 开头也不是绝对路径、不存在、不是目录）。
	ErrBadPath = errors.New("err.shared.badPath")
	// ErrBadAccess access 取值不合法。
	ErrBadAccess = errors.New("err.shared.badAccess")
	// ErrDuplicate 同一路径重复登记。
	ErrDuplicate = errors.New("err.shared.duplicate")
	// ErrNotShared 该路径不在共享列表里，或共享根内找不到这个文件。
	ErrNotShared = errors.New("err.shared.notShared")
	// ErrPathEscape 访问路径逃出共享目录（.. 或符号链接指向根外）。
	ErrPathEscape = errors.New("err.shared.pathEscape")
	// ErrAccessDenied 该目录的权限不允许这次操作（ro 不能写、rw 不能删 …）。
	ErrAccessDenied = errors.New("err.shared.accessDenied")
	// ErrPermissionDenied 本机操作权限为禁止，拒绝全部远端共享请求。
	ErrPermissionDenied = errors.New("err.shared.permissionDenied")
	// ErrBadRequest 通道请求载荷不合法。
	ErrBadRequest = errors.New("err.shared.badRequest")
)

// Entry 一条共享目录：目录路径（家目录内 ~/ 写法，家目录外为本机绝对路径）与权限。
type Entry struct {
	Path   string `json:"path"`
	Access string `json:"access"`
}

// Store shared.json 的读写入口。并发安全：所有方法内部加锁。
type Store struct {
	mu   sync.Mutex
	path string
	// home 本机家目录覆盖（测试用临时目录）；空 = os.UserHomeDir()。
	home string

	entries  []Entry
	extras   map[string]json.RawMessage
	haveFile bool
	modTime  time.Time
	size     int64

	// onChange 写入成功后的回调（锁外调用）；空 = 不通知。
	onChange func()
}

// SetOnChange 设置「写入成功后」的回调。回调在锁外执行，里面可以放心调
// List 等方法，不会自锁。传 nil 取消回调。
func (s *Store) SetOnChange(fn func()) {
	s.mu.Lock()
	s.onChange = fn
	s.mu.Unlock()
}

// fireChange 取当前回调并在锁外调用它。调用方必须先释放 s.mu。
func (s *Store) fireChange() {
	s.mu.Lock()
	fn := s.onChange
	s.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// New 构造目录表。dir 传空时用 os.UserConfigDir()/lanlink。
//
// 构造本身不读盘、不创建目录：文件不存在是首次启动的正常状态（空列表）。
func New(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("拿不到用户配置目录：%w", err)
		}
		dir = filepath.Join(base, appDir)
	}
	return &Store{
		path:    filepath.Join(dir, fileName),
		entries: []Entry{},
		extras:  map[string]json.RawMessage{},
	}, nil
}

// SetHome 指定本机家目录（~ 展开到哪里）。留空用 os.UserHomeDir()。
func (s *Store) SetHome(home string) { s.home = home }

// Path 目录表的完整路径（日志用）。
func (s *Store) Path() string { return s.path }

// List 返回当前共享目录的拷贝。
//
// 读之前先 stat 文件：mtime 或大小变了就重新解析（手工编辑即时生效）。
// 解析失败返回上一次可用的值 + 带原因的错误，绝不覆盖用户的文件。
func (s *Store) List() ([]Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return cloneEntries(s.entries), err
	}
	return cloneEntries(s.entries), nil
}

// Add 新增一条共享目录。目录必须存在且是目录；重复路径报错。
func (s *Store) Add(p, access string) error {
	if err := s.addLocked(p, access); err != nil {
		return err
	}
	s.fireChange() // 锁外回调
	return nil
}

func (s *Store) addLocked(p, access string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clean, err := normalizePath(p)
	if err != nil {
		return err
	}
	if err := checkAccess(access); err != nil {
		return err
	}
	if err := s.refreshLocked(); err != nil {
		return err
	}
	for _, e := range s.entries {
		if e.Path == clean {
			return fmt.Errorf("%w：目录 %s 已经在共享列表里", ErrDuplicate, clean)
		}
	}
	abs, err := s.absDir(clean)
	if err != nil {
		return err
	}
	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("%w：目录 %s 不存在", ErrBadPath, clean)
		}
		return fmt.Errorf("%w：目录 %s 无法访问：%v", ErrBadPath, clean, err)
	}
	if !info.IsDir() {
		return fmt.Errorf("%w：%s 不是目录", ErrBadPath, clean)
	}
	next := append(cloneEntries(s.entries), Entry{Path: clean, Access: access})
	return s.writeLocked(next, cloneExtras(s.extras))
}

// SetAccess 改一条共享目录的权限。路径必须已登记。
func (s *Store) SetAccess(p, access string) error {
	if err := s.setAccessLocked(p, access); err != nil {
		return err
	}
	s.fireChange() // 锁外回调
	return nil
}

func (s *Store) setAccessLocked(p, access string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clean, err := normalizePath(p)
	if err != nil {
		return err
	}
	if err := checkAccess(access); err != nil {
		return err
	}
	if err := s.refreshLocked(); err != nil {
		return err
	}
	next := cloneEntries(s.entries)
	found := false
	for i := range next {
		if next[i].Path == clean {
			next[i].Access = access
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("%w：目录 %s 不在共享列表里", ErrNotShared, clean)
	}
	return s.writeLocked(next, cloneExtras(s.extras))
}

// Remove 删掉一条共享目录。路径必须已登记。
func (s *Store) Remove(p string) error {
	if err := s.removeLocked(p); err != nil {
		return err
	}
	s.fireChange() // 锁外回调
	return nil
}

func (s *Store) removeLocked(p string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	clean, err := normalizePath(p)
	if err != nil {
		return err
	}
	if err := s.refreshLocked(); err != nil {
		return err
	}
	next := make([]Entry, 0, len(s.entries))
	found := false
	for _, e := range s.entries {
		if e.Path == clean {
			found = true
			continue
		}
		next = append(next, e)
	}
	if !found {
		return fmt.Errorf("%w：目录 %s 不在共享列表里", ErrNotShared, clean)
	}
	return s.writeLocked(next, cloneExtras(s.extras))
}

// Lookup 取一条已登记的共享目录。
func (s *Store) Lookup(p string) (Entry, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	clean, err := normalizePath(p)
	if err != nil {
		return Entry{}, err
	}
	if err := s.refreshLocked(); err != nil {
		return Entry{}, err
	}
	for _, e := range s.entries {
		if e.Path == clean {
			return e, nil
		}
	}
	return Entry{}, fmt.Errorf("%w：目录 %s 不在共享列表里", ErrNotShared, clean)
}

// normalizePath 把目录路径归一：~/ 开头写法按家目录相对路径清理（~/../x 这种
// 越界写法仍拒收）；绝对路径按本机路径清理（共享目录允许家目录外的目录，如
// Windows 的 E:\shared、macOS 的 /Volumes/...）。其它写法拒收。
func normalizePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("%w：目录路径为空", ErrBadPath)
	}
	if !strings.HasPrefix(p, "~/") {
		if filepath.IsAbs(p) {
			return filepath.Clean(p), nil
		}
		return "", fmt.Errorf("%w：%q 必须以 ~/ 开头或是绝对路径", ErrBadPath, p)
	}
	rest := strings.TrimPrefix(p, "~/")
	c := path.Clean("./" + rest)
	if c == ".." || strings.HasPrefix(c, "../") {
		return "", fmt.Errorf("%w：%q 指到家目录之外", ErrBadPath, p)
	}
	if c == "." {
		return "~/", nil
	}
	return "~/" + c, nil
}

// checkAccess 校验权限取值。
func checkAccess(access string) error {
	switch access {
	case AccessRO, AccessRW, AccessModify:
		return nil
	}
	return fmt.Errorf("%w：字段 access 的值不合法：%q（只能是 %s / %s / %s）",
		ErrBadAccess, access, AccessRO, AccessRW, AccessModify)
}

// accessLevel 权限高低：只读 < 读写 < 可改。
func accessLevel(a string) int {
	switch a {
	case AccessRO:
		return 1
	case AccessRW:
		return 2
	case AccessModify:
		return 3
	}
	return 0
}

// homeDir 本机家目录。
func (s *Store) homeDir() (string, error) {
	if s.home != "" {
		return s.home, nil
	}
	h, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("拿不到用户主目录：%w", err)
	}
	return h, nil
}

// absDir 把入库写法展开成绝对路径（不解析符号链接）：~/ 开头按家目录展开，
// 绝对路径原样返回清理后的本机路径。
func (s *Store) absDir(p string) (string, error) {
	if filepath.IsAbs(p) {
		return filepath.Clean(p), nil
	}
	if !strings.HasPrefix(p, "~/") {
		return "", fmt.Errorf("%w：%q 必须以 ~/ 开头或是绝对路径", ErrBadPath, p)
	}
	home, err := s.homeDir()
	if err != nil {
		return "", err
	}
	rest := strings.TrimPrefix(p, "~/")
	return filepath.Join(home, filepath.FromSlash(rest)), nil
}

// resolve 把共享根内的相对路径解析成绝对路径，并拒绝任何逃出共享根的情形：
//   - 绝对路径、`..` 段 → 直接 ErrPathEscape；
//   - 符号链接（包括中间目录的符号链接）指向共享根之外 → ErrPathEscape。
//
// 做法：先 Clean 做前缀校验；再沿路径向上找第一个真实存在的祖先，对它
// EvalSymlinks 解析符号链接，把剩下的段拼回去，最后用 filepath.Rel 确认
// 结果仍在共享根（根也先 EvalSymlinks，避免根本身是符号链接时误判）。
func (s *Store) resolve(entry Entry, rel string) (string, error) {
	root, err := s.absDir(entry.Path)
	if err != nil {
		return "", err
	}
	rel = strings.TrimSpace(rel)
	if filepath.IsAbs(rel) || strings.HasPrefix(rel, "~") {
		return "", fmt.Errorf("%w：路径 %q 必须是共享目录内的相对路径", ErrPathEscape, rel)
	}
	c := filepath.Clean(filepath.FromSlash(rel))
	if c == ".." || strings.HasPrefix(c, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w：路径 %q 含 .. 指到共享目录之外", ErrPathEscape, rel)
	}
	joined := filepath.Join(root, c)
	relToRoot, rerr := filepath.Rel(root, joined)
	if rerr != nil || relToRoot == ".." || strings.HasPrefix(relToRoot, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w：路径 %q 指到共享目录之外", ErrPathEscape, rel)
	}

	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", fmt.Errorf("%w：共享目录 %s 无法解析：%v", ErrNotShared, entry.Path, err)
	}
	// 逐级向上找第一个存在的祖先，解析符号链接后拼回剩余段。
	p := joined
	var suffix []string
	for {
		if _, lerr := os.Lstat(p); lerr == nil {
			break
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		suffix = append([]string{filepath.Base(p)}, suffix...)
		p = parent
	}
	real, err := filepath.EvalSymlinks(p)
	if err != nil {
		return "", fmt.Errorf("%w：路径 %q 无法解析：%v", ErrPathEscape, rel, err)
	}
	full := filepath.Join(append([]string{real}, suffix...)...)
	inside, ierr := filepath.Rel(realRoot, full)
	if ierr != nil || inside == ".." || strings.HasPrefix(inside, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w：路径 %q 经符号链接指到共享目录之外", ErrPathEscape, rel)
	}
	return full, nil
}

// parsed 一次解析的结果。
type parsed struct {
	entries []Entry
	extras  map[string]json.RawMessage
}

// parse 解析文件内容。逐字段解析：哪条目录的哪个字段不对能直接点名，
// 未知顶层键的原文留下来写回时带上。
func parse(raw []byte) (parsed, error) {
	out := parsed{entries: []Entry{}, extras: map[string]json.RawMessage{}}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] != '{' {
			return out, fmt.Errorf("%w：顶层应为 JSON 对象", ErrCorrupt)
		}
		return out, fmt.Errorf("%w：%s", ErrCorrupt, describeJSONError(raw, err))
	}
	if top == nil {
		return out, fmt.Errorf("%w：顶层应为 JSON 对象", ErrCorrupt)
	}
	if v, ok := top["dirs"]; ok {
		var entries []Entry
		if err := json.Unmarshal(v, &entries); err != nil {
			return out, fmt.Errorf("%w：字段 dirs 的值不合法：%v", ErrCorrupt, err)
		}
		seen := map[string]bool{}
		for i, e := range entries {
			clean, err := normalizePath(e.Path)
			if err != nil {
				return out, fmt.Errorf("%w：第 %d 条目录：%v", ErrCorrupt, i+1, err)
			}
			if err := checkAccess(e.Access); err != nil {
				return out, fmt.Errorf("%w：第 %d 条目录 %s：%v", ErrCorrupt, i+1, clean, err)
			}
			if seen[clean] {
				return out, fmt.Errorf("%w：第 %d 条目录 %s 重复登记", ErrCorrupt, i+1, clean)
			}
			seen[clean] = true
			out.entries = append(out.entries, Entry{Path: clean, Access: e.Access})
		}
	}
	for k, v := range top {
		if k != "dirs" {
			out.extras[k] = v
		}
	}
	return out, nil
}

// describeJSONError 把 json 的语法错误翻成带行号的说明（和 settings 同口径）。
func describeJSONError(raw []byte, err error) string {
	var se *json.SyntaxError
	if errors.As(err, &se) {
		off := int(se.Offset)
		if off > len(raw) {
			off = len(raw)
		}
		if off < 0 {
			off = 0
		}
		line := 1 + bytes.Count(raw[:off], []byte("\n"))
		if strings.Contains(se.Error(), "unexpected end") {
			return fmt.Sprintf("第 %d 行附近 JSON 不完整（文件被截断？）", line)
		}
		return fmt.Sprintf("第 %d 行附近语法错误：%v", line, se)
	}
	return err.Error()
}

// encode 序列化：dirs 按当前值写，未知顶层字段原文带回。
func encode(entries []Entry, extras map[string]json.RawMessage) ([]byte, error) {
	obj := make(map[string]json.RawMessage, len(extras)+1)
	for k, v := range extras {
		if k != "dirs" {
			obj[k] = v
		}
	}
	if entries == nil {
		entries = []Entry{}
	}
	b, err := json.Marshal(entries)
	if err != nil {
		return nil, fmt.Errorf("序列化共享目录失败：%w", err)
	}
	obj["dirs"] = b
	raw, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化共享目录失败：%w", err)
	}
	return append(raw, '\n'), nil
}

// refreshLocked 检查磁盘文件是否有变化并重载。调用方须持锁。
func (s *Store) refreshLocked() error {
	info, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// 文件不存在：空列表；曾经读到过又被删掉也退回空列表。
			s.entries = []Entry{}
			s.extras = map[string]json.RawMessage{}
			s.haveFile = false
			s.modTime = time.Time{}
			s.size = 0
			return nil
		}
		return fmt.Errorf("读取 %s 失败：%w", s.path, err)
	}
	if s.haveFile && info.ModTime().Equal(s.modTime) && info.Size() == s.size {
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return fmt.Errorf("读取 %s 失败：%w", s.path, err)
	}
	p, perr := parse(raw)
	if perr != nil {
		// 保留上一次可用值，不更新 modTime —— 下次还会再试，文件改好了立刻恢复。
		return fmt.Errorf("%s：%w", s.path, perr)
	}
	s.entries = p.entries
	s.extras = p.extras
	s.haveFile = true
	s.modTime = info.ModTime()
	s.size = info.Size()
	return nil
}

// writeLocked 原子写盘并更新内存状态。调用方须持锁。
func (s *Store) writeLocked(entries []Entry, extras map[string]json.RawMessage) error {
	raw, err := encode(entries, extras)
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
	if err := s.backupLocked(); err != nil {
		return err
	}
	if err := writeAtomic(s.path, raw); err != nil {
		return err
	}
	s.entries = cloneEntries(entries)
	s.extras = cloneExtras(extras)
	if info, err := os.Stat(s.path); err == nil {
		s.haveFile = true
		s.modTime = info.ModTime()
		s.size = info.Size()
	} else {
		s.haveFile = false
	}
	return nil
}

// backupLocked 把当前文件拷成 shared.json.bak（没有旧文件不算错）。
func (s *Store) backupLocked() error {
	old, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取旧共享目录表失败（未备份，未写入）：%w", err)
	}
	bak := s.path + bakSuffix
	if err := os.WriteFile(bak, old, filePerm); err != nil {
		return fmt.Errorf("写备份文件失败（未写入）：%w", err)
	}
	if err := os.Chmod(bak, filePerm); err != nil {
		return fmt.Errorf("备份文件权限收紧失败（未写入）：%w", err)
	}
	return nil
}

// writeAtomic 同目录写 tmp → fsync → close → chmod → rename；任何一步失败
// 都删掉 tmp，不留残留。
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
		return fmt.Errorf("替换共享目录表失败：%w", err)
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func cloneEntries(in []Entry) []Entry {
	if len(in) == 0 {
		return []Entry{}
	}
	out := make([]Entry, len(in))
	copy(out, in)
	return out
}

func cloneExtras(in map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
