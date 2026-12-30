// Package uiapi 读界面结构（窗口列表 + 辅助功能树），不靠截图猜。
//
// # 选型（两个候选比较后的结论）
//
// macOS：直接调 ApplicationServices 的 Accessibility API（AXUIElement +
// AXUIElementCopyAttributeValue 递归 kAXChildrenAttribute），用 cgo 包一层。
// 另一候选是 robotgo：它只有鼠标键盘事件和少量窗口信息，没有 AX 树遍历，
// 满足不了 ui.tree / ui.find，故不用；窗口列表用 CoreGraphics 的
// CGWindowListCopyWindowInfo（拿到前后台顺序、标题、owner、bounds）。
//
// Windows：候选 go-ole（已经是本仓库的间接依赖）只封装 IDispatch / IDispatchEx，
// IUIAutomation 需要手写 COM vtable 调用。本轮 Windows 侧只实现窗口枚举
// （user32 EnumWindows），ui.tree / ui.find 在 Windows 上返回 err.uiapi.unsupported
// 并写明原因——不假装支持、不返回空结果当成功。
//
// # 已知限制
//
//   - 读其它应用的 AX 树需要「辅助功能」授权（macOS）。未授权时 ui.tree / ui.find /
//     window.list 一律返回 err.uiapi.permissionDenied 并附指引，不返回空列表当成功。
//   - 只读：本轮不提供点击 / 设值等写操作。
//   - AX 树按 maxDepth 截断，遍历节点总数另有硬上限（防止病态应用卡死调用方）。
package uiapi

import (
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// 错误码统一 err.<域>.<名>。
var (
	// ErrPermissionDenied 缺少「辅助功能」授权（或系统拒绝访问目标应用）。
	ErrPermissionDenied = errors.New("err.uiapi.permissionDenied")
	// ErrUnsupported 当前平台不支持该能力。
	ErrUnsupported = errors.New("err.uiapi.unsupported")
	// ErrAppNotFound app 参数解析不到进程（没有这个名字的窗口 / pid）。
	ErrAppNotFound = errors.New("err.uiapi.appNotFound")
	// ErrInvalidArgument 参数不合法（例如 ui.find 一个条件都没给）。
	ErrInvalidArgument = errors.New("err.uiapi.invalidArgument")
	// ErrFailed 枚举 / 遍历失败。
	ErrFailed = errors.New("err.uiapi.failed")
)

// PermissionHint 辅助功能未授权时的指引（照抄到错误文案里）。
const PermissionHint = "请到 系统设置 → 隐私与安全性 → 辅助功能 里勾选 LanLink，然后重新启动应用"

func errPermissionDenied() error {
	return fmt.Errorf("%w：%s", ErrPermissionDenied, PermissionHint)
}

// 上限（与 MCP 工具口径一致）。
const (
	DefaultMaxDepth = 6
	MaxDepth        = 12
	DefaultMaxNodes = 300
	MaxNodes        = 1000
	MaxMatches      = 50
)

// Window 一个顶层窗口。Front=true 表示当前前台窗口（列表按前后台顺序返回）。
type Window struct {
	Title    string `json:"title"`
	App      string `json:"app"`
	PID      int    `json:"pid"`
	X        int    `json:"x"`
	Y        int    `json:"y"`
	Width    int    `json:"width"`
	Height   int    `json:"height"`
	Front    bool   `json:"front"`
	WindowID string `json:"windowId"`
}

// Node 辅助功能树上的一个节点。
type Node struct {
	Role     string
	Title    string
	Value    string
	X        int
	Y        int
	Width    int
	Height   int
	Children []*Node
}

// Match ui.find 的一个命中节点。
type Match struct {
	Path   string
	Role   string
	Title  string
	Value  string
	X      int
	Y      int
	Width  int
	Height int
}

// TreeResult ui.tree 的结果：缩进文本 + 计数。
type TreeResult struct {
	App       string
	PID       int
	Text      string
	Nodes     int // 文本里实际写出的节点数
	Total     int // 树里的节点总数
	Truncated bool
}

// FindResult ui.find 的结果。
type FindResult struct {
	App       string
	PID       int
	Matches   []Match
	Total     int
	Truncated bool
}

// Backend 平台实现（单测注入假实现，不碰真机）。
type Backend interface {
	// Permission 是否已获「辅助功能」授权（Windows 恒为 true）。
	Permission() (bool, error)
	// Windows 顶层窗口列表，按前后台顺序（第 0 个是前台窗口）。
	Windows() ([]Window, error)
	// ResolveApp 把 app（进程名或 pid 字符串；空 = 前台应用）解析成 pid。
	ResolveApp(app string) (int, error)
	// Tree 返回该 pid 的辅助功能树，深度上限 maxDepth（根算第 0 层）。
	Tree(pid int, maxDepth int) (*Node, error)
}

// Options 构造参数。
type Options struct {
	Backend Backend
	Logger  *slog.Logger
}

// Service 界面结构读取服务。
type Service struct {
	be  Backend
	log *slog.Logger
	now func() time.Time
}

// New 构造服务；Backend 留空用当前平台的实现。
func New(o Options) *Service {
	be := o.Backend
	if be == nil {
		be = platformBackend()
	}
	log := o.Logger
	if log == nil {
		log = slog.Default()
	}
	return &Service{be: be, log: log, now: time.Now}
}

// Permission 辅助功能授权状态。
func (s *Service) Permission() (bool, error) {
	if s == nil || s.be == nil {
		return false, fmt.Errorf("%w：本平台没有界面树后端", ErrUnsupported)
	}
	return s.be.Permission()
}

func (s *Service) requirePermission() error {
	ok, err := s.Permission()
	if err != nil {
		return err
	}
	if !ok {
		return errPermissionDenied()
	}
	return nil
}

// Windows 顶层窗口列表（按前后台顺序，第一个 Front=true）。
func (s *Service) Windows() ([]Window, error) {
	if s == nil || s.be == nil {
		return nil, fmt.Errorf("%w：本平台没有界面树后端", ErrUnsupported)
	}
	if err := s.requirePermission(); err != nil {
		return nil, err
	}
	ws, err := s.be.Windows()
	if err != nil {
		return nil, err
	}
	out := make([]Window, 0, len(ws))
	for i, w := range ws {
		w.Front = i == 0
		out = append(out, w)
	}
	return out, nil
}

// Tree 读某个应用的辅助功能树，渲染成缩进文本并按 maxNodes 截断。
func (s *Service) Tree(app string, maxDepth, maxNodes int) (TreeResult, error) {
	var res TreeResult
	if s == nil || s.be == nil {
		return res, fmt.Errorf("%w：本平台没有界面树后端", ErrUnsupported)
	}
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	if maxDepth > MaxDepth {
		maxDepth = MaxDepth
	}
	if maxNodes <= 0 {
		maxNodes = DefaultMaxNodes
	}
	if maxNodes > MaxNodes {
		maxNodes = MaxNodes
	}
	if err := s.requirePermission(); err != nil {
		return res, err
	}
	pid, err := s.be.ResolveApp(app)
	if err != nil {
		return res, err
	}
	root, err := s.be.Tree(pid, maxDepth)
	if err != nil {
		return res, err
	}
	if root == nil {
		return res, fmt.Errorf("%w：pid %d 没有可读的界面树", ErrFailed, pid)
	}
	text, nodes, total, trunc := RenderTree(root, maxNodes)
	return TreeResult{App: app, PID: pid, Text: text, Nodes: nodes, Total: total, Truncated: trunc}, nil
}

// Find 在辅助功能树里找节点。role / title / titleContains 至少给一个。
func (s *Service) Find(app, role, title, titleContains string, maxDepth int) (FindResult, error) {
	var res FindResult
	if s == nil || s.be == nil {
		return res, fmt.Errorf("%w：本平台没有界面树后端", ErrUnsupported)
	}
	role = strings.TrimSpace(role)
	title = strings.TrimSpace(title)
	titleContains = strings.TrimSpace(titleContains)
	if role == "" && title == "" && titleContains == "" {
		return res, fmt.Errorf("%w：ui.find 至少要给 role / title / titleContains 之一", ErrInvalidArgument)
	}
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	if maxDepth > MaxDepth {
		maxDepth = MaxDepth
	}
	if err := s.requirePermission(); err != nil {
		return res, err
	}
	pid, err := s.be.ResolveApp(app)
	if err != nil {
		return res, err
	}
	root, err := s.be.Tree(pid, maxDepth)
	if err != nil {
		return res, err
	}
	if root == nil {
		return res, fmt.Errorf("%w：pid %d 没有可读的界面树", ErrFailed, pid)
	}
	ms, total, trunc := CollectMatches(root, role, title, titleContains, MaxMatches)
	return FindResult{App: app, PID: pid, Matches: ms, Total: total, Truncated: trunc}, nil
}

// ── 纯函数（不依赖平台，单测直接测）──────────────────────────────

// RenderTree 把树渲染成缩进文本（每层两个空格），节点数限制在 maxNodes。
//
// 返回：
//   - text：写出的文本（被截断的部分不写）；
//   - nodes：写进文本的节点数；
//   - total：整棵树（在已给的深度范围内）的节点总数；
//   - truncated：total > maxNodes。
//
// 每个节点一行：`角色 "标题" value=… (x,y wxh) [0/1/2]`，方括号里是路径。
func RenderTree(root *Node, maxNodes int) (text string, nodes int, total int, truncated bool) {
	if root == nil {
		return "", 0, 0, false
	}
	if maxNodes <= 0 {
		maxNodes = DefaultMaxNodes
	}
	if maxNodes > MaxNodes {
		maxNodes = MaxNodes
	}
	var b strings.Builder
	var walk func(n *Node, depth int, path string)
	walk = func(n *Node, depth int, path string) {
		if n == nil {
			return
		}
		total++
		if nodes >= maxNodes {
			truncated = true
		} else {
			nodes++
			b.WriteString(strings.Repeat("  ", depth))
			b.WriteString(formatNode(n))
			b.WriteString(" [")
			b.WriteString(path)
			b.WriteString("]\n")
		}
		for i, c := range n.Children {
			walk(c, depth+1, path+"/"+strconv.Itoa(i))
		}
	}
	walk(root, 0, "0")
	return b.String(), nodes, total, truncated
}

// formatNode 一个节点的单行描述。
func formatNode(n *Node) string {
	parts := []string{n.Role}
	if n.Title != "" {
		parts = append(parts, strconv.Quote(n.Title))
	}
	if n.Value != "" {
		parts = append(parts, "value="+strconv.Quote(n.Value))
	}
	parts = append(parts, fmt.Sprintf("(%d,%d %dx%d)", n.X, n.Y, n.Width, n.Height))
	return strings.Join(parts, " ")
}

// normalizeRole 角色比对口径：忽略大小写，允许带或不带 "AX" 前缀
// （macOS 给的是 AXButton，调用方常写 Button）。
func normalizeRole(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "ax")
	return s
}

// MatchNode 判断一个节点是否满足过滤条件（role 精确、title 精确、titleContains 包含，
// 任一给定条件都要满足；全部留空时由调用方报参数错误）。
func MatchNode(n *Node, role, title, titleContains string) bool {
	if n == nil {
		return false
	}
	if role != "" && normalizeRole(n.Role) != normalizeRole(role) {
		return false
	}
	if title != "" && !strings.EqualFold(n.Title, title) {
		return false
	}
	if titleContains != "" && !strings.Contains(strings.ToLower(n.Title), strings.ToLower(titleContains)) {
		return false
	}
	return true
}

// CollectMatches 遍历树找命中节点，最多收 maxResults 条。
// total 是命中总数（不受 maxResults 限制），truncated = total > maxResults。
func CollectMatches(root *Node, role, title, titleContains string, maxResults int) (ms []Match, total int, truncated bool) {
	if root == nil {
		return nil, 0, false
	}
	if maxResults <= 0 {
		maxResults = MaxMatches
	}
	var walk func(n *Node, path string)
	walk = func(n *Node, path string) {
		if n == nil {
			return
		}
		if MatchNode(n, role, title, titleContains) {
			total++
			if len(ms) < maxResults {
				ms = append(ms, Match{
					Path: path, Role: n.Role, Title: n.Title, Value: n.Value,
					X: n.X, Y: n.Y, Width: n.Width, Height: n.Height,
				})
			} else {
				truncated = true
			}
		}
		for i, c := range n.Children {
			walk(c, path+"/"+strconv.Itoa(i))
		}
	}
	walk(root, "0")
	return ms, total, truncated
}
