package mcp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"time"

	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

// 第一批注册的 6 个工具名（与 DESIGN-BRIEF 规则五一致：其它工具暂不注册，
// 不注册空壳，免得 agent 以为能用）。
const (
	ToolNodeList = "node.list"
	ToolExec     = "exec"
	ToolFSStat   = "fs.stat"
	ToolFSRead   = "fs.read"
	ToolFSGrep   = "fs.grep"
	ToolLogRead  = "log.read"

	// 第二批 7 个。
	ToolFSTail    = "fs.tail"
	ToolFSPut     = "fs.put"
	ToolFSGet     = "fs.get"
	ToolExecBG    = "exec.bg"
	ToolJobStatus = "job.status"
	ToolJobLog    = "job.log"
	ToolJobKill   = "job.kill"
)

// ToolNames 已注册的工具名（node.list 的能力字段也用它）。
var ToolNames = []string{
	ToolNodeList, ToolExec, ToolFSStat, ToolFSRead, ToolFSGrep, ToolLogRead,
	ToolFSTail, ToolFSPut, ToolFSGet, ToolExecBG, ToolJobStatus, ToolJobLog, ToolJobKill,
	ToolScreenshotList, ToolScreenshotCapture, ToolFileSend, ToolPermissionStatus,
	ToolDisplayList, ToolWindowList, ToolUITree, ToolUIFind,
	ToolInputEvent, ToolInputPermission,
}

// ServerVersion 写进 MCP server 实现信息里。
const ServerVersion = "0.1.0"

// NewServer 构造 MCP server 并注册 6 个工具。
//
// 每个工具的参数都带 node（留空 = 本机），返回结构体带 host + UTC 时间戳；
// 出错一律通过返回 error 走 MCP 的 isError 结果，不静默返回空。
func NewServer(svc *Service) *mcpsdk.Server {
	if svc == nil {
		svc = &Service{Local: &Local{}}
	}
	srv := mcpsdk.NewServer(&mcpsdk.Implementation{
		Name:    "lanlink",
		Version: ServerVersion,
	}, nil)

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolNodeList,
		Description: "列出已配对设备与本机（ID、名称、在线状态、地址、可用工具）。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ NodeListIn) (*mcpsdk.CallToolResult, NodeListOut, error) {
		return nil, svc.NodeList(ctx), nil
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolExec,
		Description: "在目标设备上执行一条命令（argv 数组，不经 shell 拼接）。返回 rc、stdout、stderr；输出超 64KB 截断并给出原始字节数。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ExecIn) (*mcpsdk.CallToolResult, ExecOut, error) {
		out, err := svc.Exec(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSStat,
		Description: "查看目标设备上一个路径的大小、是否目录、修改时间与权限位。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSStatIn) (*mcpsdk.CallToolResult, FSStatOut, error) {
		out, err := svc.FSStat(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSRead,
		Description: "按字节分页读取目标设备上的文本文件（offset/limit），返回内容与文件大小；非 UTF-8 内容按字节读并标 lossy。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSReadIn) (*mcpsdk.CallToolResult, FSReadOut, error) {
		out, err := svc.FSRead(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSGrep,
		Description: "在目标设备的文件或目录里按正则（RE2）逐行搜索，返回 file:line 与命中行；可用 glob 过滤文件名、max_results 限制条数。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSGrepIn) (*mcpsdk.CallToolResult, FSGrepOut, error) {
		out, err := svc.FSGrep(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolLogRead,
		Description: "读取目标设备的日志文件（path 留空用该设备的日志路径），按 offset/limit 分页。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSReadIn) (*mcpsdk.CallToolResult, FSReadOut, error) {
		out, err := svc.LogRead(ctx, in)
		return nil, out, err
	})

	// ── 第二批 7 个 ────────────────────────────────────────────────

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSTail,
		Description: "读目标设备上文件末尾 N 行（默认 200，上限 500），返回 lines、truncated、size；文件不存在/不可读报出路径。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSTailIn) (*mcpsdk.CallToolResult, FSTailOut, error) {
		out, err := svc.FSTail(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSPut,
		Description: "把内容原子写到目标设备上的指定路径（同目录临时文件 → fsync → rename，权限 0600）；可给 sha256 校验，不符则不覆盖并报错。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSPutIn) (*mcpsdk.CallToolResult, FSPutOut, error) {
		out, err := svc.FSPut(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSGet,
		Description: "按字节区间读目标设备上的文件（offset/limit，默认 256KB，单次上限 1MB；跨机单次最多 32KB），返回 base64 数据、sha256、剩余字节数与 eof，可按 offset 续读。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSGetIn) (*mcpsdk.CallToolResult, FSGetOut, error) {
		out, err := svc.FSGet(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolExecBG,
		Description: "在目标设备上后台启动一条命令（argv 数组，不经 shell），立刻返回 job_id；用 job.status / job.log / job.kill 跟踪。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ExecBGIn) (*mcpsdk.CallToolResult, ExecBGOut, error) {
		out, err := svc.ExecBG(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolJobStatus,
		Description: "查后台任务状态（running / done / failed）、退出码、起止时间、输出总字节数与是否截断。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in JobStatusIn) (*mcpsdk.CallToolResult, JobStatusOut, error) {
		out, err := svc.JobStatus(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolJobLog,
		Description: "按 offset/limit 取后台任务的输出中段（stdout+stderr 合并），返回 content、size 与 eof。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in JobLogIn) (*mcpsdk.CallToolResult, JobLogOut, error) {
		out, err := svc.JobLog(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolJobKill,
		Description: "终止一个后台任务（job.kill）。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in JobKillIn) (*mcpsdk.CallToolResult, JobKillOut, error) {
		out, err := svc.JobKill(ctx, in)
		return nil, out, err
	})

	// ── 第三批 4 个：复用已有后端（截屏 / 发文件 / 权限查询）──────────

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolScreenshotList,
		Description: "列出某台设备的显示器（id、像素宽高、是否主屏、缩放）；node 留空表示本机。对方操作权限为禁止时返回明确拒绝原因。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ScreenshotListIn) (*mcpsdk.CallToolResult, ScreenshotListOut, error) {
		out, err := svc.ScreenshotList(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolScreenshotCapture,
		Description: "截取某台设备一块显示器的画面并保存到本机，返回保存路径、字节数与宽高；display 留空表示主屏。缺屏幕录制授权回 err.screenshot.permissionDenied，全黑帧回 err.screenshot.blackFrame。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ScreenshotCaptureIn) (*mcpsdk.CallToolResult, ScreenshotCaptureOut, error) {
		out, err := svc.ScreenshotCapture(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFileSend,
		Description: "把本机一个文件发给已配对的目标设备（node 必填），返回传输 id、字节数、对方落盘后的文件名；对方操作权限为禁止时回 err.transfer.permissionDenied。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FileSendIn) (*mcpsdk.CallToolResult, FileSendOut, error) {
		out, err := svc.FileSend(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolPermissionStatus,
		Description: "查本机（只查本机，node 必须留空）的屏幕录制 / 辅助功能授权状态；没有现成接口的项返回 unknown 并写明原因。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in PermissionStatusIn) (*mcpsdk.CallToolResult, PermissionStatusOut, error) {
		out, err := svc.PermissionStatus(ctx, in)
		return nil, out, err
	})

	// ── 第四批 4 个：界面结构（display.list / window.list / ui.tree / ui.find）──

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolDisplayList,
		Description: "列出某台设备的显示器（id、像素宽高、是否主屏、缩放）；与 screenshot.list 同一份数据，node 留空表示本机。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in DisplayListIn) (*mcpsdk.CallToolResult, ScreenshotListOut, error) {
		out, err := svc.DisplayList(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolWindowList,
		Description: "列出某台设备的顶层窗口（title、app、pid、x/y/宽高、front、windowId），按前后台顺序；缺辅助功能授权回 err.uiapi.permissionDenied。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in WindowListIn) (*mcpsdk.CallToolResult, WindowListOut, error) {
		out, err := svc.WindowList(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolUITree,
		Description: "读某台设备上某个应用的辅助功能树，返回缩进文本与 nodes/total/truncated；app 留空表示前台应用，maxDepth 默认 6（上限 12），maxNodes 默认 300（上限 1000）。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in UITreeIn) (*mcpsdk.CallToolResult, UITreeOut, error) {
		out, err := svc.UITree(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolUIFind,
		Description: "在辅助功能树里找节点：role / title / titleContains 至少给一个，返回 path、role、title、value 与位置；多于 50 条截断并置 truncated。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in UIFindIn) (*mcpsdk.CallToolResult, UIFindOut, error) {
		out, err := svc.UIFind(ctx, in)
		return nil, out, err
	})

	// ── 第五批 2 个：键鼠控制 ─────────────────────────────────────
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolInputEvent,
		Description: "向目标设备注入一条键鼠事件（type：move/moveTo/mouseDown/mouseUp/click/rightClick/scroll/keyDown/keyUp/type）。未获辅助功能授权回 err.input.permissionDenied 加指引，对方操作权限为禁止回带设备名的拒绝。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in InputEventIn) (*mcpsdk.CallToolResult, InputEventOut, error) {
		out, err := svc.InputEvent(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolInputPermission,
		Description: "查询目标设备键鼠注入所需的辅助功能授权状态（granted / hint）。未授权时 hint 给出「系统设置 → 隐私与安全性 → 辅助功能」指引。",
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in InputPermissionIn) (*mcpsdk.CallToolResult, InputPermissionOut, error) {
		out, err := svc.InputPermission(ctx, in)
		return nil, out, err
	})

	return srv
}

// RunStdio 用 stdio 传输跑 MCP server（供 `lanlink mcp:stdio` 子命令用）。
// 注意 stdio 模式下 stdout 是协议通道，日志一律走 stderr（调用方负责把 slog 输出指到 stderr）。
func RunStdio(ctx context.Context, svc *Service) error {
	srv := NewServer(svc)
	return srv.Run(ctx, &mcpsdk.StdioTransport{})
}

// LoopbackAddr 默认的回环监听地址：只绑本机回环，不绑 0.0.0.0。
const LoopbackAddr = "127.0.0.1:0"

// HTTPHandler 返回 Streamable HTTP 的 http.Handler（给测试和 http.Serve 用）。
func HTTPHandler(svc *Service, log *slog.Logger) http.Handler {
	return HTTPHandlerWithServer(NewServer(svc), log)
}

// HTTPHandlerWithServer 用给到的 MCP server 构造 Streamable HTTP 的 http.Handler。
// 把 server 单独传进来是为了把会话表暴露出去（界面要显示当前客户端数）。
func HTTPHandlerWithServer(srv *mcpsdk.Server, log *slog.Logger) http.Handler {
	opts := &mcpsdk.StreamableHTTPOptions{}
	if log != nil {
		opts.Logger = log
	}
	return mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, opts)
}

// HTTPServer 回环 HTTP 的 MCP 入口。
type HTTPServer struct {
	srv    *http.Server
	mcpSrv *mcpsdk.Server
	addr   string
	ln     net.Listener
}

// StartHTTP 在 127.0.0.1 上起 MCP 的 HTTP 入口（端口 0 = 系统分配，真实端口读 Addr）。
// 只绑回环地址：MCP 工具能执行命令，绝不能暴露到局域网。
func StartHTTP(ctx context.Context, svc *Service, addr string, log *slog.Logger) (*HTTPServer, error) {
	if strings.TrimSpace(addr) == "" {
		addr = LoopbackAddr
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("%s：监听地址不合法：%v", ErrInvalidArgument, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("%s：MCP HTTP 只允许绑定回环地址（127.0.0.1 / ::1），收到 %q", ErrInvalidArgument, host)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("%s：监听 %s 失败：%v", ErrRemoteFailed, addr, err)
	}
	mcpSrv := NewServer(svc)
	srv := &http.Server{
		Handler:           HTTPHandlerWithServer(mcpSrv, log),
		ReadHeaderTimeout: 10 * time.Second,
	}
	hs := &HTTPServer{srv: srv, mcpSrv: mcpSrv, addr: ln.Addr().String(), ln: ln}
	go func() {
		if serr := srv.Serve(ln); serr != nil && !errors.Is(serr, http.ErrServerClosed) {
			if log != nil {
				log.Warn("MCP HTTP 服务退出", "err", serr)
			}
		}
	}()
	_ = ctx
	return hs, nil
}

// Addr 实际监听地址（host:port）。
func (h *HTTPServer) Addr() string { return h.addr }

// Clients 当前已建立的 MCP 会话数（界面显示用）。
func (h *HTTPServer) Clients() int {
	if h == nil || h.mcpSrv == nil {
		return 0
	}
	n := 0
	for range h.mcpSrv.Sessions() {
		n++
	}
	return n
}

// Close 关掉 HTTP 服务。
func (h *HTTPServer) Close() error {
	if h == nil || h.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return h.srv.Shutdown(ctx)
}
