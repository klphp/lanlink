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
		Description: toolDescriptions[ToolNodeList],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, _ NodeListIn) (*mcpsdk.CallToolResult, NodeListOut, error) {
		return nil, svc.NodeList(ctx), nil
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolExec,
		Description: toolDescriptions[ToolExec],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ExecIn) (*mcpsdk.CallToolResult, ExecOut, error) {
		out, err := svc.Exec(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSStat,
		Description: toolDescriptions[ToolFSStat],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSStatIn) (*mcpsdk.CallToolResult, FSStatOut, error) {
		out, err := svc.FSStat(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSRead,
		Description: toolDescriptions[ToolFSRead],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSReadIn) (*mcpsdk.CallToolResult, FSReadOut, error) {
		out, err := svc.FSRead(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSGrep,
		Description: toolDescriptions[ToolFSGrep],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSGrepIn) (*mcpsdk.CallToolResult, FSGrepOut, error) {
		out, err := svc.FSGrep(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolLogRead,
		Description: toolDescriptions[ToolLogRead],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSReadIn) (*mcpsdk.CallToolResult, FSReadOut, error) {
		out, err := svc.LogRead(ctx, in)
		return nil, out, err
	})

	// ── 第二批 7 个 ────────────────────────────────────────────────

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSTail,
		Description: toolDescriptions[ToolFSTail],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSTailIn) (*mcpsdk.CallToolResult, FSTailOut, error) {
		out, err := svc.FSTail(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSPut,
		Description: toolDescriptions[ToolFSPut],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSPutIn) (*mcpsdk.CallToolResult, FSPutOut, error) {
		out, err := svc.FSPut(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFSGet,
		Description: toolDescriptions[ToolFSGet],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FSGetIn) (*mcpsdk.CallToolResult, FSGetOut, error) {
		out, err := svc.FSGet(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolExecBG,
		Description: toolDescriptions[ToolExecBG],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ExecBGIn) (*mcpsdk.CallToolResult, ExecBGOut, error) {
		out, err := svc.ExecBG(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolJobStatus,
		Description: toolDescriptions[ToolJobStatus],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in JobStatusIn) (*mcpsdk.CallToolResult, JobStatusOut, error) {
		out, err := svc.JobStatus(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolJobLog,
		Description: toolDescriptions[ToolJobLog],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in JobLogIn) (*mcpsdk.CallToolResult, JobLogOut, error) {
		out, err := svc.JobLog(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolJobKill,
		Description: toolDescriptions[ToolJobKill],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in JobKillIn) (*mcpsdk.CallToolResult, JobKillOut, error) {
		out, err := svc.JobKill(ctx, in)
		return nil, out, err
	})

	// ── 第三批 4 个：复用已有后端（截屏 / 发文件 / 权限查询）──────────

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolScreenshotList,
		Description: toolDescriptions[ToolScreenshotList],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ScreenshotListIn) (*mcpsdk.CallToolResult, ScreenshotListOut, error) {
		out, err := svc.ScreenshotList(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolScreenshotCapture,
		Description: toolDescriptions[ToolScreenshotCapture],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in ScreenshotCaptureIn) (*mcpsdk.CallToolResult, ScreenshotCaptureOut, error) {
		out, err := svc.ScreenshotCapture(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolFileSend,
		Description: toolDescriptions[ToolFileSend],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in FileSendIn) (*mcpsdk.CallToolResult, FileSendOut, error) {
		out, err := svc.FileSend(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolPermissionStatus,
		Description: toolDescriptions[ToolPermissionStatus],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in PermissionStatusIn) (*mcpsdk.CallToolResult, PermissionStatusOut, error) {
		out, err := svc.PermissionStatus(ctx, in)
		return nil, out, err
	})

	// ── 第四批 4 个：界面结构（display.list / window.list / ui.tree / ui.find）──

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolDisplayList,
		Description: toolDescriptions[ToolDisplayList],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in DisplayListIn) (*mcpsdk.CallToolResult, ScreenshotListOut, error) {
		out, err := svc.DisplayList(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolWindowList,
		Description: toolDescriptions[ToolWindowList],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in WindowListIn) (*mcpsdk.CallToolResult, WindowListOut, error) {
		out, err := svc.WindowList(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolUITree,
		Description: toolDescriptions[ToolUITree],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in UITreeIn) (*mcpsdk.CallToolResult, UITreeOut, error) {
		out, err := svc.UITree(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolUIFind,
		Description: toolDescriptions[ToolUIFind],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in UIFindIn) (*mcpsdk.CallToolResult, UIFindOut, error) {
		out, err := svc.UIFind(ctx, in)
		return nil, out, err
	})

	// ── 第五批 2 个：键鼠控制 ─────────────────────────────────────
	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolInputEvent,
		Description: toolDescriptions[ToolInputEvent],
	}, func(ctx context.Context, _ *mcpsdk.CallToolRequest, in InputEventIn) (*mcpsdk.CallToolResult, InputEventOut, error) {
		out, err := svc.InputEvent(ctx, in)
		return nil, out, err
	})

	mcpsdk.AddTool(srv, &mcpsdk.Tool{
		Name:        ToolInputPermission,
		Description: toolDescriptions[ToolInputPermission],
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
