package mcp

// 第三批工具（4 个）：screenshot.list / screenshot.capture / file.send / permission.status。
//
// 这一批不新写平台 API，只把已有后端能力包成 MCP 工具：
//   - 本机截屏   → internal/screenshot（Displays / Capture / PermissionStatus）
//   - 跨机截屏   → internal/remote（screen.displays / screen.capture 通道）
//   - 发文件     → internal/transfer（file.send 通道）
//
// 跨机时「被请求方按本机操作权限自动应答」由这些包既有的通道处理器负责
// （remote.Server / transfer.Receiver 已注册在 pair.Server 上，禁止时回带
// 原因的拒绝），这里不再注册第二份同名 op，只把错误原样透传。

// 第三批的工具名。
const (
	ToolScreenshotList    = "screenshot.list"
	ToolScreenshotCapture = "screenshot.capture"
	ToolFileSend          = "file.send"
	ToolPermissionStatus  = "permission.status"
)

// 权限状态取值（permission.status）。
const (
	PermGranted = "granted"
	PermDenied  = "denied"
	PermUnknown = "unknown"
)

// ── screenshot.list ─────────────────────────────────────────────

// ScreenshotListIn screenshot.list 的入参。
type ScreenshotListIn struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
}

// DisplayInfo 一台显示器：id、像素宽高、是否主屏、缩放。
// Scale 跨机时取不到（通道里的显示器信息不含缩放），记 0 表示未知。
type DisplayInfo struct {
	ID      string  `json:"id"`
	Name    string  `json:"name,omitempty"`
	Width   int     `json:"width"`
	Height  int     `json:"height"`
	Primary bool    `json:"primary"`
	Scale   float64 `json:"scale"`
}

// ScreenshotListOut screenshot.list 的返回。
type ScreenshotListOut struct {
	Host     string        `json:"host"`
	At       string        `json:"at"`
	Displays []DisplayInfo `json:"displays"`
}

// ── screenshot.capture ──────────────────────────────────────────

// ScreenshotCaptureIn screenshot.capture 的入参。display 留空 = 主屏。
type ScreenshotCaptureIn struct {
	Node    string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Display string `json:"display,omitempty" jsonschema:"显示器 ID；留空表示主屏"`
}

// ScreenshotCaptureOut screenshot.capture 的返回：本机保存后的路径、字节数与宽高。
type ScreenshotCaptureOut struct {
	Host    string `json:"host"`
	At      string `json:"at"`
	Path    string `json:"path"`
	Bytes   int    `json:"bytes"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Format  string `json:"format,omitempty"`
	Display string `json:"display"`
}

// ── file.send ───────────────────────────────────────────────────

// FileSendIn file.send 的入参：node 必填，path 为本机绝对路径。
type FileSendIn struct {
	Node string `json:"node" jsonschema:"目标设备 ID 或设备名（必填，不能留空）"`
	Path string `json:"path" jsonschema:"本机待发送文件的绝对路径"`
}

// FileSendOut file.send 的返回：传输 id、字节数、对方落盘后的文件名。
type FileSendOut struct {
	Host       string `json:"host"`
	At         string `json:"at"`
	TransferID string `json:"transferId"`
	Bytes      int64  `json:"bytes"`
	Name       string `json:"name"`
}

// ── permission.status ───────────────────────────────────────────

// PermissionStatusIn permission.status 的入参（只查本机；node 非空会报错）。
type PermissionStatusIn struct {
	Node string `json:"node,omitempty" jsonschema:"留空；本工具只查本机授权状态"`
}

// PermissionStatusOut permission.status 的返回。
// 没有现成接口的项返回 unknown 并写明原因，不编造 true。
type PermissionStatusOut struct {
	Host                  string `json:"host"`
	At                    string `json:"at"`
	ScreenRecording       string `json:"screenRecording"`
	ScreenRecordingReason string `json:"screenRecordingReason,omitempty"`
	Accessibility         string `json:"accessibility"`
	AccessibilityReason   string `json:"accessibilityReason,omitempty"`
}
