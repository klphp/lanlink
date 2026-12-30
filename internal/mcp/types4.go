package mcp

// 第四批工具（4 个）：display.list / window.list / ui.tree / ui.find。
//
// 口径：
//   - display.list 直接复用第三批 screenshot.list 的实现（internal/screenshot 的
//     Displays()，跨机走 screen.displays 通道），不重复实现。
//   - window.list / ui.tree / ui.find 走 internal/uiapi（读辅助功能树，不靠截图猜）。
//     本机直接调 uiapi.Service；跨机走 pair 通道（mcp.windows / mcp.uitree /
//     mcp.uifind），被请求方按本机「操作权限」自动应答，禁止时回
//     err.mcp.permissionDenied 并写明对方设备名。
//   - 缺「辅助功能」授权时一律回 err.uiapi.permissionDenied 并附指引，
//     绝不返回空列表当成功。

// 第四批的工具名。
const (
	ToolDisplayList = "display.list"
	ToolWindowList  = "window.list"
	ToolUITree      = "ui.tree"
	ToolUIFind      = "ui.find"
)

// 第四批的远程操作名。
const (
	OpWindows = "mcp.windows"
	OpUITree  = "mcp.uitree"
	OpUIFind  = "mcp.uifind"
)

// ── display.list ────────────────────────────────────────────────

// DisplayListIn display.list 的入参（复用 screenshot.list）。
type DisplayListIn struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
}

// ── window.list ─────────────────────────────────────────────────

// WindowListIn window.list 的入参。
type WindowListIn struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
}

// WindowInfo 一个顶层窗口。按前后台顺序返回，front=true 的是前台窗口。
type WindowInfo struct {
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

// WindowListOut window.list 的返回。
type WindowListOut struct {
	Host    string       `json:"host"`
	At      string       `json:"at"`
	Windows []WindowInfo `json:"windows"`
}

// ── ui.tree ─────────────────────────────────────────────────────

// UITreeIn ui.tree 的入参。app 留空 = 前台应用；maxDepth 默认 6（上限 12）、
// maxNodes 默认 300（上限 1000）。
type UITreeIn struct {
	Node     string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	App      string `json:"app,omitempty" jsonschema:"应用名或 pid；留空表示前台应用"`
	MaxDepth int    `json:"maxDepth,omitempty" jsonschema:"树深度上限，默认 6，最大 12"`
	MaxNodes int    `json:"maxNodes,omitempty" jsonschema:"节点数上限，默认 300，最大 1000；超出会截断并置 truncated"`
}

// UITreeOut ui.tree 的返回：缩进文本 + 计数。
type UITreeOut struct {
	Host      string `json:"host"`
	At        string `json:"at"`
	App       string `json:"app,omitempty"`
	PID       int    `json:"pid"`
	Text      string `json:"text"`
	Nodes     int    `json:"nodes"`
	Total     int    `json:"total"`
	Truncated bool   `json:"truncated"`
}

// ── ui.find ─────────────────────────────────────────────────────

// UIFindIn ui.find 的入参。role / title / titleContains 至少给一个。
type UIFindIn struct {
	Node          string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	App           string `json:"app,omitempty" jsonschema:"应用名或 pid；留空表示前台应用"`
	Role          string `json:"role,omitempty" jsonschema:"节点角色，例如 AXButton / Button（忽略大小写与 AX 前缀）"`
	Title         string `json:"title,omitempty" jsonschema:"节点标题，精确匹配（忽略大小写）"`
	TitleContains string `json:"titleContains,omitempty" jsonschema:"节点标题包含该子串（忽略大小写）"`
	MaxDepth      int    `json:"maxDepth,omitempty" jsonschema:"搜索深度上限，默认 6，最大 12"`
}

// UIMatch ui.find 的一个命中节点。
type UIMatch struct {
	Path   string `json:"path"`
	Role   string `json:"role"`
	Title  string `json:"title,omitempty"`
	Value  string `json:"value,omitempty"`
	X      int    `json:"x"`
	Y      int    `json:"y"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

// UIFindOut ui.find 的返回；命中超过 50 条就截断并置 truncated。
type UIFindOut struct {
	Host      string    `json:"host"`
	At        string    `json:"at"`
	App       string    `json:"app,omitempty"`
	PID       int       `json:"pid"`
	Matches   []UIMatch `json:"matches"`
	Total     int       `json:"total"`
	Truncated bool      `json:"truncated"`
}
