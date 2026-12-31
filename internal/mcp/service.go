package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/transfer"
	"github.com/klphp/lanlink/internal/uiapi"
)

// 工具实现：node 解析 + 本机/跨机分发。
//
// 每个工具的参数都带 node（设备 ID 或设备名；留空 = 本机）：
//   - 空    → 直接调用本机 Local；
//   - 已配对 → 走注入的 Caller（生产环境是 pair.Call 可信通道）；
//   - 其它  → err.mcp.unknownNode（不猜、不按前缀模糊匹配）。

// Caller 向一台已配对设备发一条通道请求。生产实现走 pair.Call；测试注入假实现。
type Caller interface {
	Call(ctx context.Context, op string, in any, out any) error
}

// Service 6 个工具的实现入口。
type Service struct {
	Local *Local
	Peers *pair.Peers
	Ident *pair.Identity
	Log   *slog.Logger
	// NewCaller 为远端调用构造 Caller（nil = 用 pair.Call 的真实实现）。
	NewCaller func(peer pair.Peer) Caller
	// Lookup 可选的在线状态查询（discovery 的设备表）；nil 时在线状态按 false 报。
	Lookup func(id string) (addr string, online bool)
	// Probe 可选的主动存活兜底（pair.Liveness.Alive）：mDNS 收不到应答时，
	// 已配对设备仍可能由直连探测判为可达。nil 时不启用。
	Probe func(id string) bool
	// ── 第三批工具复用的已有后端（nil 时相关工具返回不可用错误，不静默）──
	// Shot 本机截屏服务（screenshot.list / screenshot.capture / permission.status）。
	Shot *screenshot.Service
	// ShotRemote 跨机截屏客户端（screen.displays / screen.capture 通道）。
	ShotRemote *remote.Client
	// Sender 发送文件（file.send 通道）。
	Sender *transfer.Sender

	// UI 本机界面树服务（window.list / ui.tree / ui.find，internal/uiapi）。
	UI *uiapi.Service

	// ── 第五批：键鼠控制复用的已有后端（nil 时相关工具返回不可用错误，不静默）──
	// Input 本机键鼠注入服务（input.event / input.permission）。
	Input *input.Service
	// InputClient 跨机键鼠注入发起方（通道操作 input.event）。
	InputClient *input.Client
}

func (s *Service) log() *slog.Logger {
	if s != nil && s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// resolve 把 node 参数解析成本机或一台已配对设备。
func (s *Service) resolve(node string) (peer pair.Peer, isLocal bool, err error) {
	n := strings.TrimSpace(node)
	if n == "" {
		return pair.Peer{}, true, nil
	}
	if s.Peers == nil {
		return pair.Peer{}, false, fmt.Errorf("%s：%s（本机没有配对记录，无法跨机）", ErrUnknownNode, n)
	}
	// 先按设备 ID 精确匹配。
	if p, ok := s.Peers.Get(n); ok {
		return p, false, nil
	}
	// 再按设备名精确匹配；同名多台不猜，按未知设备报。
	var hit *pair.Peer
	for _, p := range s.Peers.List() {
		if p.Name != n {
			continue
		}
		if hit != nil {
			return pair.Peer{}, false, fmt.Errorf("%s：%s（有多台同名设备，请用设备 ID）", ErrUnknownNode, n)
		}
		cp := p
		hit = &cp
	}
	if hit != nil {
		return *hit, false, nil
	}
	return pair.Peer{}, false, fmt.Errorf("%s：%s（不在已配对列表里）", ErrUnknownNode, n)
}

func (s *Service) caller(peer pair.Peer) Caller {
	if s.NewCaller != nil {
		return s.NewCaller(peer)
	}
	return &peerCaller{ident: s.Ident, peer: peer, log: s.log()}
}

// checkPermissionText 被请求方按本机操作权限自动应答；禁止时写明是对哪台设备拒绝的。
func checkPermissionText(perm, localName string) error {
	if strings.EqualFold(strings.TrimSpace(perm), "deny") {
		return fmt.Errorf("%s：对方设备（%s）的操作权限为禁止", ErrPermissionDenied, localName)
	}
	return nil
}

// Exec 执行命令（argv，不经 shell）。
func (s *Service) Exec(ctx context.Context, in ExecIn) (ExecOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return ExecOut{}, err
	}
	if local {
		return s.Local.Exec(ctx, in)
	}
	var out ExecOut
	if err := s.caller(peer).Call(ctx, OpExec, in, &out); err != nil {
		return ExecOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// FSStat 查路径属性。
func (s *Service) FSStat(ctx context.Context, in FSStatIn) (FSStatOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSStatOut{}, err
	}
	if local {
		return s.Local.FSStat(in)
	}
	var out FSStatOut
	if err := s.caller(peer).Call(ctx, OpFSStat, in, &out); err != nil {
		return FSStatOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// FSRead 分页读文本文件。
func (s *Service) FSRead(ctx context.Context, in FSReadIn) (FSReadOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSReadOut{}, err
	}
	if local {
		return s.Local.FSRead(in)
	}
	var out FSReadOut
	if err := s.caller(peer).Call(ctx, OpFSRead, in, &out); err != nil {
		return FSReadOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// FSGrep 按正则搜文件内容。
func (s *Service) FSGrep(ctx context.Context, in FSGrepIn) (FSGrepOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSGrepOut{}, err
	}
	if local {
		return s.Local.FSGrep(in)
	}
	var out FSGrepOut
	if err := s.caller(peer).Call(ctx, OpFSGrep, in, &out); err != nil {
		return FSGrepOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// LogRead 读日志文件；跨机时 path 留空由对端决定自己的日志。
func (s *Service) LogRead(ctx context.Context, in FSReadIn) (FSReadOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSReadOut{}, err
	}
	if local {
		return s.Local.LogRead(in)
	}
	var out FSReadOut
	if err := s.caller(peer).Call(ctx, OpLogRead, in, &out); err != nil {
		return FSReadOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// NodeList 返回本机 + 已配对设备（ID、名称、在线、地址、能力）。
func (s *Service) NodeList(ctx context.Context) NodeListOut {
	out := NodeListOut{Host: "", At: s.Local.at(), Nodes: []NodeInfo{}}
	host := ""
	if s.Local != nil {
		host = s.Local.Host
		out.Host = host
		out.Nodes = append(out.Nodes, NodeInfo{
			ID:     s.localID(),
			Name:   host,
			Local:  true,
			Online: true,
			Paired: true,
			Tools:  ToolNames,
		})
	}
	if s.Peers != nil {
		for _, p := range s.Peers.List() {
			info := NodeInfo{
				ID:     p.ID,
				Name:   p.Name,
				Local:  false,
				Paired: true,
				Addr:   p.Addr,
				Tools:  ToolNames,
			}
			if s.Lookup != nil {
				if addr, online := s.Lookup(p.ID); true {
					if addr != "" {
						info.Addr = addr
					}
					info.Online = online
				}
			}
			// mDNS 收不到应答时的兜底：已配对设备直连探测通过（TTL 内）
			// 也算在线，地址用配对记录里记的那个（上一轮探测学到的端口）。
			if !info.Online && s.Probe != nil && s.Probe(p.ID) {
				info.Online = true
				if info.Addr == "" {
					info.Addr = p.Addr
				}
			}
			out.Nodes = append(out.Nodes, info)
		}
	}
	return out
}

func (s *Service) localID() string {
	if s.Ident != nil {
		return s.Ident.ID
	}
	return ""
}

func nameOr(got, fallback string) string {
	if strings.TrimSpace(got) != "" {
		return got
	}
	return fallback
}

// ── 被请求方：把 5 个操作注册到配对通道 ────────────────────────────

// RemoteServer 被请求方：按本机 opPermission 自动应答，不弹确认框。
type RemoteServer struct {
	Local  *Local
	Name   func() string // 本机显示名（写进拒绝文案）
	OpPerm func() string // 本机操作权限：allow / deny
	Log    *slog.Logger
	// UI 本机界面树服务（window.list / ui.tree / ui.find 的被请求方执行器）。
	UI *uiapi.Service
	// Input 本机键鼠注入服务（mcp.inputperm 的被请求方执行器；input.event 由
	// internal/input 自己的 Server 注册，不在这里重复注册）。
	Input *input.Service

	// puts fs.put 的进行中会话表（第一次用时建；进程重启即丢）。
	putsOnce sync.Once
	puts     *putSessions
}

// putTable 返回 fs.put 会话表（懒建）。
func (r *RemoteServer) putTable() *putSessions {
	r.putsOnce.Do(func() {
		r.puts = newPutSessions(func() time.Time { return time.Now() })
	})
	return r.puts
}

func (r *RemoteServer) log() *slog.Logger {
	if r != nil && r.Log != nil {
		return r.Log
	}
	return slog.Default()
}

func (r *RemoteServer) name() string {
	if r.Name != nil {
		if n := strings.TrimSpace(r.Name()); n != "" {
			return n
		}
	}
	return "本机"
}

func (r *RemoteServer) perm() string {
	if r.OpPerm != nil {
		return r.OpPerm()
	}
	return "allow"
}

// Register 把两批共 12 个操作挂到通道服务端：
//
//	第一批 mcp.exec / mcp.fsstat / mcp.fsread / mcp.fsgrep / mcp.logread
//	第二批 mcp.fstail / mcp.fsget / mcp.fsput / mcp.execbg / mcp.jobstatus / mcp.joblog / mcp.jobkill
func (r *RemoteServer) Register(srv *pair.Server) {
	if srv == nil {
		return
	}
	srv.Handle(OpExec, r.handle(r.exec))
	srv.Handle(OpFSStat, r.handle(r.fsstat))
	srv.Handle(OpFSRead, r.handle(r.fsread))
	srv.Handle(OpFSGrep, r.handle(r.fsgrep))
	srv.Handle(OpLogRead, r.handle(r.logread))

	// 第二批：同一个 handle 包装，先查本机操作权限再执行。
	r.putTable()
	srv.Handle(OpFSTail, r.handle(r.fstail))
	srv.Handle(OpFSGet, r.handle(r.fsget))
	srv.Handle(OpFSPut, r.handle(r.fsPut))
	srv.Handle(OpExecBG, r.handle(r.execbg))
	srv.Handle(OpJobStatus, r.handle(r.jobstatus))
	srv.Handle(OpJobLog, r.handle(r.joblog))
	srv.Handle(OpJobKill, r.handle(r.jobkill))

	// 第四批：界面结构（window.list / ui.tree / ui.find）。
	// display.list 复用第三批的 screen.displays 通道（remote.Server 已注册），这里不重复。
	srv.Handle(OpWindows, r.handle(r.windows))
	srv.Handle(OpUITree, r.handle(r.uitree))
	srv.Handle(OpUIFind, r.handle(r.uifind))

	// 第五批：键鼠控制。input.event 由 internal/input 的 Server 直接注册（同一 op），
	// 这里只注册辅助功能授权状态的查询操作。
	srv.Handle(OpInputPerm, r.handle(r.inputperm))
}

// handle 统一做三件事：解 JSON、查操作权限、调本机实现；任何失败都带明确错误码返回。
func (r *RemoteServer) handle(fn func(ctx context.Context, body json.RawMessage) (any, error)) pair.HandlerFunc {
	return func(ctx context.Context, body json.RawMessage) (any, error) {
		if err := checkPermissionText(r.perm(), r.name()); err != nil {
			r.log().Warn("跨机请求被拒：本机操作权限为禁止", "err", err)
			return nil, err
		}
		if r.Local == nil {
			return nil, errors.New(ErrRemoteFailed + "：本机执行器不可用")
		}
		return fn(ctx, body)
	}
}

func decodeBody[T any](body json.RawMessage) (T, error) {
	var in T
	if len(strings.TrimSpace(string(body))) == 0 {
		return in, nil
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return in, fmt.Errorf("%s：请求体不是合法 JSON：%v", ErrInvalidArgument, err)
	}
	return in, nil
}

func (r *RemoteServer) exec(ctx context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[ExecIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.Exec(ctx, in)
}

func (r *RemoteServer) fsstat(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[FSStatIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.FSStat(in)
}

func (r *RemoteServer) fsread(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[FSReadIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.FSRead(in)
}

func (r *RemoteServer) fsgrep(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[FSGrepIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.FSGrep(in)
}

func (r *RemoteServer) logread(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[FSReadIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.LogRead(in)
}
