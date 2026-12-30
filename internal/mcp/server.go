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
)

// ToolNames 已注册的工具名（node.list 的能力字段也用它）。
var ToolNames = []string{ToolNodeList, ToolExec, ToolFSStat, ToolFSRead, ToolFSGrep, ToolLogRead}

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
	srv := NewServer(svc)
	opts := &mcpsdk.StreamableHTTPOptions{}
	if log != nil {
		opts.Logger = log
	}
	return mcpsdk.NewStreamableHTTPHandler(func(*http.Request) *mcpsdk.Server { return srv }, opts)
}

// HTTPServer 回环 HTTP 的 MCP 入口。
type HTTPServer struct {
	srv  *http.Server
	addr string
	ln   net.Listener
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
	srv := &http.Server{
		Handler:           HTTPHandler(svc, log),
		ReadHeaderTimeout: 10 * time.Second,
	}
	hs := &HTTPServer{srv: srv, addr: ln.Addr().String(), ln: ln}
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

// Close 关掉 HTTP 服务。
func (h *HTTPServer) Close() error {
	if h == nil || h.srv == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return h.srv.Shutdown(ctx)
}
