// Package mcp 把 LanLink 的能力以 MCP 工具暴露给 agent。
//
// 第一批只注册 6 个工具：node.list / exec / fs.stat / fs.read / fs.grep / log.read。
// 传输两种：stdio（`lanlink mcp:stdio` 子命令）与回环 HTTP（只绑 127.0.0.1）。
// 跨机调用一律走 internal/pair 的可信通道（pair.Server.Handle 注册 + pair.Call 调用）。
package mcp

import "time"

// 错误码沿用 err.<域>.<名>。调用方（agent）按前缀就能分清是哪一类失败。
const (
	// ErrUnknownNode node 参数既不是本机、也不在已配对表里。
	ErrUnknownNode = "err.mcp.unknownNode"
	// ErrPermissionDenied 被请求方的操作权限为「禁止」，拒绝一切远程请求。
	ErrPermissionDenied = "err.mcp.permissionDenied"
	// ErrInvalidArgument 参数缺失或格式不对（例如 argv 为空）。
	ErrInvalidArgument = "err.mcp.invalidArgument"
	// ErrExecFailed 命令启动失败（不是退出码非 0：rc≠0 是正常结果）。
	ErrExecFailed = "err.mcp.execFailed"
	// ErrFSFailed 文件读取/枚举失败（路径不存在、权限不足等）。
	ErrFSFailed = "err.mcp.fsFailed"
	// ErrRemoteFailed 跨机调用在传输层失败，或对端回了失败。
	ErrRemoteFailed = "err.mcp.remoteFailed"
	// ErrLogUnavailable 没有可读的日志文件（未配置且默认路径不存在）。
	ErrLogUnavailable = "err.mcp.logUnavailable"
)

// 远程操作名。请求方按 op 调用，被请求方按 op 注册处理器。
const (
	OpExec    = "mcp.exec"
	OpFSStat  = "mcp.fsstat"
	OpFSRead  = "mcp.fsread"
	OpFSGrep  = "mcp.fsgrep"
	OpLogRead = "mcp.logread"
)

// ── 输入（MCP 工具的 arguments）────────────────────────────────────
//
// 每个工具的参数都带 node：设备 ID 或设备名，留空 = 本机。
// 名字不按前缀模糊匹配：找不到就返回 err.mcp.unknownNode。

// NodeArg 公共参数：所有工具都嵌一层。
type NodeArg struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
}

// NodeListIn node.list 的入参：无必填项。
type NodeListIn struct{}

// ExecIn exec 的入参。argv 不经 shell 拼接，直接 exec argv[0] + argv[1:]。
type ExecIn struct {
	Node     string   `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Argv     []string `json:"argv" jsonschema:"命令与参数，例如 [ls -l /tmp]；不经 shell 拼接"`
	Cwd      string   `json:"cwd,omitempty" jsonschema:"工作目录；留空用远端进程当前目录"`
	TimeoutS int      `json:"timeout_s,omitempty" jsonschema:"超时秒数；0 用默认 30 秒"`
}

// ExecOut exec 的返回。stdout/stderr 各超 64KB 截断并给出原始字节数。
type ExecOut struct {
	Host        string `json:"host"`
	At          string `json:"at"`
	RC          int    `json:"rc"`
	Stdout      string `json:"stdout"`
	Stderr      string `json:"stderr"`
	Truncated   bool   `json:"truncated"`
	TotalBytes  int    `json:"total_bytes"`
	StdoutBytes int    `json:"stdout_bytes"`
	StderrBytes int    `json:"stderr_bytes"`
}

// FSStatIn fs.stat 的入参。
type FSStatIn struct {
	Node string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Path string `json:"path" jsonschema:"文件或目录路径"`
}

// FSStatOut fs.stat 的返回。
type FSStatOut struct {
	Host    string `json:"host"`
	At      string `json:"at"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	IsDir   bool   `json:"is_dir"`
	ModTime string `json:"mod_time"`
	Mode    string `json:"mode"`
}

// FSReadIn fs.read / log.read 的入参。按字节 offset 分页读中段。
type FSReadIn struct {
	Node   string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Path   string `json:"path,omitempty" jsonschema:"文件路径；log.read 留空时用本机日志文件"`
	Offset int64  `json:"offset,omitempty" jsonschema:"起始字节偏移；0 表示从头读"`
	Limit  int    `json:"limit,omitempty" jsonschema:"最多读多少字节；0 用默认 64KB"`
}

// FSReadOut fs.read / log.read 的返回。lossy=true 表示内容不是合法 UTF-8，已按字节读丢替换符。
type FSReadOut struct {
	Host    string `json:"host"`
	At      string `json:"at"`
	Path    string `json:"path"`
	Content string `json:"content"`
	Offset  int64  `json:"offset"`
	Size    int64  `json:"size"`
	Lossy   bool   `json:"lossy"`
	EOF     bool   `json:"eof"`
}

// FSGrepIn fs.grep 的入参。
type FSGrepIn struct {
	Node       string `json:"node,omitempty" jsonschema:"设备 ID 或设备名；留空表示本机"`
	Pattern    string `json:"pattern" jsonschema:"正则表达式（RE2 语法）"`
	Path       string `json:"path" jsonschema:"要搜索的目录或文件"`
	Glob       string `json:"glob,omitempty" jsonschema:"文件名过滤，例如 *.go；留空不过滤"`
	MaxResults int    `json:"max_results,omitempty" jsonschema:"最多返回多少条命中；0 用默认 200"`
}

// GrepMatch 一条命中。
type GrepMatch struct {
	File string `json:"file"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

// FSGrepOut fs.grep 的返回。
type FSGrepOut struct {
	Host      string      `json:"host"`
	At        string      `json:"at"`
	Matches   []GrepMatch `json:"matches"`
	Truncated bool        `json:"truncated"`
}

// NodeInfo 一台设备（node.list 的条目）。
type NodeInfo struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Local    bool     `json:"local"`
	Online   bool     `json:"online"`
	Paired   bool     `json:"paired"`
	Addr     string   `json:"addr,omitempty"`
	LastSeen string   `json:"last_seen,omitempty"`
	Tools    []string `json:"capabilities"`
}

// NodeListOut node.list 的返回。
type NodeListOut struct {
	Host  string     `json:"host"`
	At    string     `json:"at"`
	Nodes []NodeInfo `json:"nodes"`
}

// nowUTC 统一的 UTC 时间戳格式（多机时间线对齐用）。
func nowUTC() string { return time.Now().UTC().Format(time.RFC3339Nano) }
