// Package settings 本机设置的 JSON 存储。
//
// 设置存成一个 JSON 文件，读写全部经由 Store：调用方拿到的永远是拷贝，
// 不存在「调用方持有结构体指针、绕开锁改字段」的路径。
//
// 落盘与可靠性规则（每一条都是踩过坑的）：
//  1. 路径：os.UserConfigDir()/lanlink/settings.json（目录 0700、文件 0600）。
//  2. 原子写：同目录写 settings.json.tmp → Sync → Close → Rename 覆盖；
//     覆盖前先把旧文件拷成 settings.json.bak，写残了还有一份能捡回来。
//  3. 单写者：Store 自带互斥锁，所有修改走 Set / Patch；Get 返回拷贝。
//  4. 损坏的 JSON 不重置：解析失败绝不把用户文件覆盖成默认值。保留原文件、
//     保留上一次可用值（首次启动就读坏时用默认值跑，文件不动），并把带原因
//     的错误返回给调用方。
//  5. 外部改动重载：每次 Get 先 stat，mtime 变了就重新解析（手工编辑即时
//     生效）；重载失败同第 4 条。
//  6. 值不合法报错并点名字段，不静默回落默认值；只有「文件/键不存在」才用默认值。
//  7. 文件不存在 = 首次启动：返回默认值、不报错、不写盘，第一次 Set 才创建。
//  8. 未知字段原样保留：读进来再写回去不能把用户文件写残（以后加字段不丢数据）。
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// 取值常量。代码里别再手敲这些字面量。
const (
	ConfigModeLocal  = "local"
	ConfigModeFollow = "follow"

	OpPermissionAllow = "allow"
	OpPermissionDeny  = "deny"

	FormatPNG  = "png"
	FormatJPEG = "jpeg"

	// FixedScreenshotFormat 截屏格式对外固定为 png：不再让用户选。
	// FormatJPEG 保留常量只是为了读得懂旧 settings.json 里的历史取值。
	FixedScreenshotFormat = FormatPNG
	// FixedClipboardLimit 剪贴板历史保留条数固定 99：不再让用户改。
	FixedClipboardLimit = 99
)

// 文件名与目录名。
const (
	appDir    = "lanlink"
	fileName  = "settings.json"
	tmpSuffix = ".tmp"
	bakSuffix = ".bak"
	dirPerm   = 0o700
	filePerm  = 0o600
)

// Settings 本机设置。JSON 字段一律小写驼峰。
//
// 这份结构体只描述「已知字段」；文件里多出来的未知字段由 Store 单独保存，
// 写回时原样带回去 —— 旧版本读到新版本写的文件，不能把新字段抹掉。
type Settings struct {
	// ConfigMode 配置修改权限：local 自主（默认）/ follow 跟随。
	ConfigMode string `json:"configMode"`
	// OpPermission 操作权限：allow 允许（默认）/ deny 禁止。总开关。
	OpPermission string `json:"opPermission"`
	// ClipboardLimit 剪贴板历史保留条数。固定 99（FixedClipboardLimit），
	// 字段保留只为兼容旧 settings.json：读到别的值按 99 跑并存回旧值不动。
	ClipboardLimit int `json:"clipboardLimit"`
	// DeviceName 设备显示名；留空时运行期用主机名，这里不写死。
	DeviceName string `json:"deviceName"`
	// ReceiveDir 接收文件目录：家目录内用 ~/ 开头写法，家目录外为本机绝对路径。
	ReceiveDir string `json:"receiveDir"`
	// ScreenshotDir 截屏保存目录：同样 ~/ 开头写法或本机绝对路径。
	ScreenshotDir string `json:"screenshotDir"`
	// ScreenshotFormat 截屏格式。固定 png（FixedScreenshotFormat），
	// 字段保留只为兼容旧 settings.json：读到别的值按 png 跑并存回旧值不动。
	ScreenshotFormat string `json:"screenshotFormat"`
	// AutoStart 开机自启动。
	AutoStart bool `json:"autoStart"`
	// McpEnabled MCP 回环入口开关（默认开）。和别的设置一样能本机 / 远程改，
	// 改完落盘，重启后按它决定是否启动 MCP 入口。
	McpEnabled bool `json:"mcpEnabled"`
	// AllowScreenCapture 允许对方设备截取本机屏幕（默认开）。关掉后本机
	// 处理 screen.capture / screen.displays 一律拒绝（err.screenshot.disabled）。
	// 只能在本机改：不进远程设置白名单，远程 settings.get 的快照里也不含它。
	AllowScreenCapture bool `json:"allowScreenCapture"`
}

// Default 默认值。文件或键不存在时用它填充。
//
// screenshotDir 按运行平台给默认值：Windows 用 ~/Pictures/lanlink/screenshots，
// 其它平台用 ~/Library/Application Support/lanlink/screenshots。
func Default() Settings {
	return Settings{
		ConfigMode:         ConfigModeLocal,
		OpPermission:       OpPermissionAllow,
		ClipboardLimit:     FixedClipboardLimit,
		DeviceName:         "",
		ReceiveDir:         DefaultReceiveDir(),
		ScreenshotDir:      DefaultScreenshotDir(),
		ScreenshotFormat:   FixedScreenshotFormat,
		AutoStart:          false,
		McpEnabled:         true,
		AllowScreenCapture: true,
	}
}

// 默认目录（家目录内写法）。
const (
	// legacyReceiveDir 是 Windows 上旧版本写进文件的 mac 写法默认值。
	legacyReceiveDir = "~/Downloads/LanLink"

	darwinReceiveDir = "~/Downloads/LanLink"

	darwinScreenshotDir  = "~/Library/Application Support/lanlink/screenshots"
	windowsScreenshotDir = "~/Pictures/lanlink/screenshots"
)

// DefaultReceiveDir 按运行平台返回默认接收目录。
// Windows 用系统「下载」Known Folder 下的 LanLink（下载目录被重定向到别的盘时
// 跟着走），取不到时回落 ~/Downloads/LanLink；其它平台固定家目录内写法。
func DefaultReceiveDir() string { return defaultReceiveDir(runtime.GOOS, platformDownloadsDir) }

func defaultReceiveDir(goos string, knownDownloads func() string) string {
	if goos == "windows" {
		if d := strings.TrimSpace(knownDownloads()); d != "" {
			// 不用 filepath.Join：这个函数在非 Windows 上也被测试调用，
			// Join 会用当前平台的分隔符，把 Windows 路径拼成混合斜杠。
			return strings.TrimRight(d, `\/`) + `\` + "LanLink"
		}
	}
	return darwinReceiveDir
}

// isLegacyReceiveDir 判断值是不是旧版本在 Windows 上写进去的 mac 写法默认值
// （~/Downloads/LanLink）。只有当平台默认已变成别的绝对路径时才算旧值。
func isLegacyReceiveDir(goos, v, platformDefault string) bool {
	return goos == "windows" &&
		strings.TrimSpace(v) == legacyReceiveDir &&
		platformDefault != legacyReceiveDir
}

// DefaultScreenshotDir 按运行平台返回默认截屏目录。
func DefaultScreenshotDir() string { return defaultScreenshotDir(runtime.GOOS) }

func defaultScreenshotDir(goos string) string {
	if goos == "windows" {
		return windowsScreenshotDir
	}
	return darwinScreenshotDir
}

// isLegacyMacScreenshotDir 判断值是不是旧版本在 Windows 上写进去的 mac 路径
// （~/Library/Application Support/lanlink/screenshots）。
func isLegacyMacScreenshotDir(goos, v string) bool {
	return goos == "windows" &&
		strings.Contains(filepath.ToSlash(v), "Library/Application Support/lanlink")
}

// knownKeys 已知字段表。不在表里的键读进来存 extras、写回去原样带上。
var knownKeys = map[string]bool{
	"configMode":         true,
	"opPermission":       true,
	"clipboardLimit":     true,
	"deviceName":         true,
	"receiveDir":         true,
	"screenshotDir":      true,
	"screenshotFormat":   true,
	"autoStart":          true,
	"mcpEnabled":         true,
	"allowScreenCapture": true,
}

// parsed 一次解析的结果：已知字段（缺的填默认值）+ 未知字段原文。
type parsed struct {
	settings Settings
	extras   map[string]json.RawMessage
}

// parse 解析文件内容。逐字段解析而不是整体 Unmarshal 到结构体：
// 这样哪个字段类型/取值不对能直接点名，且未知字段的原文能留下来。
func parse(raw []byte) (parsed, error) {
	out := parsed{settings: Default(), extras: map[string]json.RawMessage{}}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		// 顶层是数组/字符串/数字：报「顶层应为对象」比报 Go 的类型名更好读。
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] != '{' {
			return out, errors.New("JSON 解析失败：顶层应为 JSON 对象")
		}
		return out, fmt.Errorf("JSON 解析失败：%s", describeJSONError(raw, err))
	}
	if top == nil {
		return out, errors.New("JSON 解析失败：顶层应为 JSON 对象")
	}

	str := func(key string, dst *string) error {
		v, ok := top[key]
		if !ok {
			return nil
		}
		if err := json.Unmarshal(v, dst); err != nil {
			return fmt.Errorf("字段 %s 的值不合法：%v", key, err)
		}
		return nil
	}
	if err := str("configMode", &out.settings.ConfigMode); err != nil {
		return out, err
	}
	if err := str("opPermission", &out.settings.OpPermission); err != nil {
		return out, err
	}
	if err := str("deviceName", &out.settings.DeviceName); err != nil {
		return out, err
	}
	if err := str("receiveDir", &out.settings.ReceiveDir); err != nil {
		return out, err
	}
	if err := str("screenshotDir", &out.settings.ScreenshotDir); err != nil {
		return out, err
	}
	if err := str("screenshotFormat", &out.settings.ScreenshotFormat); err != nil {
		return out, err
	}
	if v, ok := top["clipboardLimit"]; ok {
		if err := json.Unmarshal(v, &out.settings.ClipboardLimit); err != nil {
			return out, fmt.Errorf("字段 clipboardLimit 的值不合法：%v", err)
		}
	}
	if v, ok := top["autoStart"]; ok {
		if err := json.Unmarshal(v, &out.settings.AutoStart); err != nil {
			return out, fmt.Errorf("字段 autoStart 的值不合法：%v", err)
		}
	}
	if v, ok := top["mcpEnabled"]; ok {
		if err := json.Unmarshal(v, &out.settings.McpEnabled); err != nil {
			return out, fmt.Errorf("字段 mcpEnabled 的值不合法：%v", err)
		}
	}
	if v, ok := top["allowScreenCapture"]; ok {
		if err := json.Unmarshal(v, &out.settings.AllowScreenCapture); err != nil {
			return out, fmt.Errorf("字段 allowScreenCapture 的值不合法：%v", err)
		}
	}

	// 值不合法一律报错并点名，不静默回落默认值。
	if err := validate(&out.settings); err != nil {
		return out, err
	}

	// 旧文件里还留着可以选格式、可以改条数时代的取值：加载时按固定值跑。
	// 不改文件本身（用户文件不动），只在运行期归一，并 warn 一次说明是哪一项。
	if out.settings.ScreenshotFormat != FixedScreenshotFormat {
		slog.Warn("截屏格式旧值按 png 处理（该选项已固定为 png）",
			"file", out.settings.ScreenshotFormat, "use", FixedScreenshotFormat)
		out.settings.ScreenshotFormat = FixedScreenshotFormat
	}
	if out.settings.ClipboardLimit != FixedClipboardLimit {
		slog.Warn("剪贴板条数旧值按固定条数处理（该选项已固定）",
			"file", out.settings.ClipboardLimit, "use", FixedClipboardLimit)
		out.settings.ClipboardLimit = FixedClipboardLimit
	}

	for k, v := range top {
		if !knownKeys[k] {
			out.extras[k] = v
		}
	}
	return out, nil
}

// describeJSONError 把 json 的语法错误翻成带行号的说明。
// 用户手工编辑 JSON 改坏了，只报 "invalid character" 找不到地方，
// 带行号才能直接跳过去看。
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

// validate 校验取值。错误信息必须点名是哪个字段 —— 用户手工改坏了文件，
// 得让他知道改哪一行。
//
// 这里只管「值本身合法不合法」（旧文件里的 jpeg 也要能读进来）；
// 「字段已固定、不接受改」的口径在 validateFixed 里，只卡写入路径。
func validate(s *Settings) error {
	switch s.ConfigMode {
	case ConfigModeLocal, ConfigModeFollow:
	default:
		return fmt.Errorf("字段 configMode 的值不合法：%q（只能是 %s 或 %s）",
			s.ConfigMode, ConfigModeLocal, ConfigModeFollow)
	}
	switch s.OpPermission {
	case OpPermissionAllow, OpPermissionDeny:
	default:
		return fmt.Errorf("字段 opPermission 的值不合法：%q（只能是 %s 或 %s）",
			s.OpPermission, OpPermissionAllow, OpPermissionDeny)
	}
	if s.ClipboardLimit <= 0 {
		return fmt.Errorf("字段 clipboardLimit 的值不合法：%d（必须是正整数）", s.ClipboardLimit)
	}
	switch s.ScreenshotFormat {
	case FormatPNG, FormatJPEG:
	default:
		return fmt.Errorf("字段 screenshotFormat 的值不合法：%q（只能是 %s 或 %s）",
			s.ScreenshotFormat, FormatPNG, FormatJPEG)
	}
	if err := checkDirPath("receiveDir", s.ReceiveDir); err != nil {
		return err
	}
	if err := checkDirPath("screenshotDir", s.ScreenshotDir); err != nil {
		return err
	}
	return nil
}

// validateFixed 两个已固定的字段不接受写入改动：
// 截屏格式固定 png（不再有 png/jpeg 可选），剪贴板条数固定 99（不再让用户改）。
// 旧 settings.json 里的历史取值走 parse 的归一化，不走这里。
func validateFixed(s *Settings) error {
	if s.ScreenshotFormat != FixedScreenshotFormat {
		return fmt.Errorf("字段 screenshotFormat 已固定为 %s，不接受修改：%q",
			FixedScreenshotFormat, s.ScreenshotFormat)
	}
	if s.ClipboardLimit != FixedClipboardLimit {
		return fmt.Errorf("字段 clipboardLimit 已固定为 %d，不接受修改：%d",
			FixedClipboardLimit, s.ClipboardLimit)
	}
	return nil
}

// checkDirPath 目录字段接受 ~/ 开头写法（家目录内）或本机绝对路径（家目录外，
// 如 Windows 的 E:\shared、macOS 的 /Volumes/...）。空串表示未设置，允许。
func checkDirPath(field, v string) error {
	if v == "" {
		return nil
	}
	if strings.HasPrefix(v, "~/") || filepath.IsAbs(v) {
		return nil
	}
	return fmt.Errorf("字段 %s 的值不合法：%q（必须以 ~/ 开头或是绝对路径）", field, v)
}

// encode 序列化：已知字段按当前值写，未知字段原文带回。
// map 序列化按键排序，两次写同一个值得到字节级相同的文件，diff 干净。
func encode(s Settings, extras map[string]json.RawMessage) ([]byte, error) {
	obj := make(map[string]json.RawMessage, len(knownKeys)+len(extras))
	for k, v := range extras {
		if !knownKeys[k] {
			obj[k] = v
		}
	}
	add := func(key string, v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Errorf("序列化字段 %s 失败：%w", key, err)
		}
		obj[key] = b
		return nil
	}
	if err := add("configMode", s.ConfigMode); err != nil {
		return nil, err
	}
	if err := add("opPermission", s.OpPermission); err != nil {
		return nil, err
	}
	if err := add("clipboardLimit", s.ClipboardLimit); err != nil {
		return nil, err
	}
	if err := add("deviceName", s.DeviceName); err != nil {
		return nil, err
	}
	if err := add("receiveDir", s.ReceiveDir); err != nil {
		return nil, err
	}
	if err := add("screenshotDir", s.ScreenshotDir); err != nil {
		return nil, err
	}
	if err := add("screenshotFormat", s.ScreenshotFormat); err != nil {
		return nil, err
	}
	if err := add("autoStart", s.AutoStart); err != nil {
		return nil, err
	}
	if err := add("mcpEnabled", s.McpEnabled); err != nil {
		return nil, err
	}
	if err := add("allowScreenCapture", s.AllowScreenCapture); err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("序列化设置失败：%w", err)
	}
	return append(raw, '\n'), nil
}

// Store 设置文件的读写入口。并发安全：所有方法内部加锁。
type Store struct {
	mu   sync.Mutex
	path string

	// goos 运行平台覆盖（测试用）；空 = runtime.GOOS。
	goos string
	// knownDownloads 系统下载目录（测试注入用）；nil = platformDownloadsDir。
	knownDownloads func() string

	// 内存中的当前值（上一次成功读到的值，或默认值）。
	cur    Settings
	extras map[string]json.RawMessage

	// haveFile 表示 cur 来自磁盘上读到的文件（false 时 cur 是默认值）。
	haveFile bool
	modTime  time.Time
	size     int64

	// onChange 写入成功后的回调（锁外调用）；空 = 不通知。
	onChange func()
}

// SetOnChange 设置「写入成功后」的回调。回调在锁外执行，里面可以放心调
// Get 等方法，不会自锁。传 nil 取消回调。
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

// New 构造 Store。dir 传空时用 os.UserConfigDir()/lanlink。
//
// 构造本身不读盘、不创建目录 —— 读取发生在 Get 里，目录在第一次 Set 时创建。
// 文件不存在是首次启动的正常状态，不是错误。
func New(dir string) (*Store, error) {
	if strings.TrimSpace(dir) == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return nil, fmt.Errorf("拿不到用户配置目录：%w", err)
		}
		dir = filepath.Join(base, appDir)
	}
	return &Store{
		path:   filepath.Join(dir, fileName),
		goos:   runtime.GOOS,
		cur:    Default(),
		extras: map[string]json.RawMessage{},
	}, nil
}

// Path 设置文件的完整路径（日志用）。
func (s *Store) Path() string { return s.path }

// Get 返回当前设置的拷贝。
//
// 读之前先 stat 文件：mtime 或大小变了就重新解析，手工编辑立即生效。
// 解析失败时返回上一次可用的值 + 带原因的错误，绝不覆盖用户的文件。
// 文件不存在返回默认值，不报错。
func (s *Store) Get() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.refreshLocked(); err != nil {
		return s.cur, err
	}
	return s.cur, nil
}

// Set 整体写入一份设置（保留文件中已有的未知字段）。
//
// 显式 Set 是调用方的主动写入：即使磁盘上当前的文件是坏的也会被覆盖——
// 但覆盖前旧文件会先拷成 .bak，坏内容还能捡回来。
func (s *Store) Set(v Settings) error {
	if err := s.setLocked(v); err != nil {
		return err
	}
	s.fireChange() // 锁外回调：回调里可能再调 Get / Patch
	return nil
}

func (s *Store) setLocked(v Settings) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := validate(&v); err != nil {
		return err
	}
	if err := validateFixed(&v); err != nil {
		return err
	}
	// 先读一遍磁盘：目的只是拿到文件里的未知字段，写回时原样带上。
	// 读不成功（文件不存在或已损坏）不阻止 Set —— Set 是调用方的主动写入，
	// 而且写之前旧文件会先存成 .bak。
	_ = s.refreshLocked()
	return s.writeLocked(v, cloneExtras(s.extras))
}

// Patch 在当前值上做局部修改并落盘：锁内完成「读 → 改 → 校验 → 写」。
// mutate 返回错误则什么都不写；返回值是写入后的新值。
//
// 磁盘上的文件损坏时 Patch 不写盘（返回错误）—— 不能在读不懂用户文件的情况下
// 拿默认值把它覆盖掉。
func (s *Store) Patch(mutate func(*Settings) error) (Settings, error) {
	next, err := s.patchLocked(mutate)
	if err != nil {
		return next, err
	}
	s.fireChange() // 锁外回调
	return next, nil
}

func (s *Store) patchLocked(mutate func(*Settings) error) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if mutate == nil {
		return Settings{}, errors.New("Patch 的修改函数为空")
	}
	if err := s.refreshLocked(); err != nil {
		return s.cur, err
	}
	next := s.cur
	if err := mutate(&next); err != nil {
		return s.cur, err
	}
	if err := validate(&next); err != nil {
		return s.cur, err
	}
	if err := validateFixed(&next); err != nil {
		return s.cur, err
	}
	if err := s.writeLocked(next, cloneExtras(s.extras)); err != nil {
		return s.cur, err
	}
	return s.cur, nil
}

// refreshLocked 检查磁盘文件是否有变化并重载。调用方须持锁。
func (s *Store) refreshLocked() error {
	info, err := os.Stat(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			// 文件不存在：首次启动用默认值；曾经读到过又被删掉也退回默认值。
			s.cur = Default()
			s.extras = map[string]json.RawMessage{}
			s.haveFile = false
			s.modTime = time.Time{}
			s.size = 0
			return nil
		}
		return fmt.Errorf("读取 %s 失败：%w", s.path, err)
	}
	// mtime 与大小都没变：内存里的值就是文件的值，不用再读。
	if s.haveFile && info.ModTime().Equal(s.modTime) && info.Size() == s.size {
		return nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return fmt.Errorf("读取 %s 失败：%w", s.path, err)
	}
	p, perr := parse(raw)
	if perr != nil {
		// 保留上一次可用值（首次就读坏时是默认值），并记着没读成功 ——
		// 不更新 modTime，下次 Get 还会再试解析，文件改好了立刻恢复。
		return fmt.Errorf("%s：%w", s.path, perr)
	}
	s.cur = p.settings
	s.extras = p.extras
	s.haveFile = true
	s.modTime = info.ModTime()
	s.size = info.Size()
	// Windows 上旧版本写进去的 mac 路径（~/Library/Application Support/...）
	// 回落本平台默认并写回；用户自己设过的其它值不动。
	if isLegacyMacScreenshotDir(s.goos, s.cur.ScreenshotDir) {
		s.cur.ScreenshotDir = defaultScreenshotDir(s.goos)
		if werr := s.writeLocked(s.cur, cloneExtras(s.extras)); werr != nil {
			return fmt.Errorf("把旧截屏目录改成本平台默认失败：%w", werr)
		}
	}
	// Windows 上 receiveDir 恰好还是旧默认 ~/Downloads/LanLink 时，
	// 改成系统「下载」目录下的 LanLink 并写回；用户改过的值不动。
	if def := s.platformReceiveDir(); isLegacyReceiveDir(s.goos, s.cur.ReceiveDir, def) {
		s.cur.ReceiveDir = def
		if werr := s.writeLocked(s.cur, cloneExtras(s.extras)); werr != nil {
			return fmt.Errorf("把旧接收目录改成本平台默认失败：%w", werr)
		}
	}
	return nil
}

// platformReceiveDir 按 Store 的运行平台（含测试注入的 goos / knownDownloads）
// 给出默认接收目录。
func (s *Store) platformReceiveDir() string {
	fn := s.knownDownloads
	if fn == nil {
		fn = platformDownloadsDir
	}
	return defaultReceiveDir(s.goos, fn)
}

// writeLocked 原子写盘并更新内存状态。调用方须持锁。
func (s *Store) writeLocked(v Settings, extras map[string]json.RawMessage) error {
	raw, err := encode(v, extras)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), dirPerm); err != nil {
		return fmt.Errorf("创建配置目录失败：%w", err)
	}
	// MkdirAll 对已存在的目录不会改权限：目录若是被别的程序或早期版本按
	// 0755 建出来的，这里显式收紧到 0700（目录是本应用专用的配置目录）。
	if err := os.Chmod(filepath.Dir(s.path), dirPerm); err != nil {
		return fmt.Errorf("配置目录权限收紧失败：%w", err)
	}
	// 覆盖前先留一份 .bak：写新文件途中出任何问题，旧内容都还在。
	if err := s.backupLocked(); err != nil {
		return err
	}
	if err := writeAtomic(s.path, raw); err != nil {
		return err
	}
	s.cur = v
	s.extras = cloneExtras(extras)
	if info, err := os.Stat(s.path); err == nil {
		s.haveFile = true
		s.modTime = info.ModTime()
		s.size = info.Size()
	} else {
		// 写成功但 stat 不到（不该发生）：标记成还没读过，下次 Get 会重新读盘。
		s.haveFile = false
	}
	return nil
}

// backupLocked 把当前文件拷成 settings.json.bak。
// 没有旧文件（首次写入）不算错，也不生成 .bak。
func (s *Store) backupLocked() error {
	old, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("读取旧设置失败（未备份，未写入）：%w", err)
	}
	bak := s.path + bakSuffix
	if err := os.WriteFile(bak, old, filePerm); err != nil {
		return fmt.Errorf("写备份文件失败（未写入）：%w", err)
	}
	// 已存在的 .bak 可能是更宽松的权限，显式收紧一次。
	if err := os.Chmod(bak, filePerm); err != nil {
		return fmt.Errorf("备份文件权限收紧失败（未写入）：%w", err)
	}
	return nil
}

// writeAtomic 同目录写 tmp → fsync → close → chmod → rename。
// rename 在同一文件系统内是原子的：进程被杀也不会留下半截 JSON。
// 任何一步失败都删掉 tmp，不留残留。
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
	// 新建的文件本来就是我们给的 0600，但内部保留了显式收紧，防止中途被换掉。
	if err := os.Chmod(tmp, filePerm); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("临时文件权限设置失败：%w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return fmt.Errorf("替换设置文件失败：%w", err)
	}
	// 目录 fsync 把 rename 本身落盘。个别文件系统不支持对目录 fsync，
	// 失败不影响已经成功的 rename，所以这里不当作错误。
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

func cloneExtras(in map[string]json.RawMessage) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
