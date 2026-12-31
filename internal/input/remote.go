package input

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/remote"
)

// OpEvent 通道操作名：把一批键鼠事件注入到接收方。
const OpEvent = "input.event"

// maxEventsPerRequest 单次请求最多带多少条事件。
//
// 通道一行上限 64KB（internal/pair 的 maxLineBytes），一条事件几十字节，
// 批量事件按批切开，一批不超过这个数。
const maxEventsPerRequest = 200

// request 请求体。
type request struct {
	Events []Event `json:"events"`
}

// response 响应体。
type response struct {
	Applied int `json:"applied"`
}

// ServerOptions 被注入方的通道处理参数。
type ServerOptions struct {
	// Service 本机注入服务（负责权限检查与事件注入）。nil = 被请求时回明确错误。
	Service *Service
	// Name 本机显示名（填进拒绝文案里）。
	Name func() string
	// OpPerm 本机操作权限读取函数，返回 "allow" / "deny"。nil = 允许。
	OpPerm func() string
	Logger *slog.Logger
}

// Server 被注入方的通道处理：注册 input.event。
type Server struct {
	svc    *Service
	name   func() string
	opPerm func() string
	log    *slog.Logger
}

// NewServer 构造被注入方处理。
func NewServer(opts ServerOptions) *Server {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	name := opts.Name
	if name == nil {
		name = func() string { return "本机" }
	}
	opPerm := opts.OpPerm
	if opPerm == nil {
		opPerm = func() string { return "allow" }
	}
	return &Server{svc: opts.Service, name: name, opPerm: opPerm, log: log}
}

// Register 把操作挂到配对通道服务端上。
func (s *Server) Register(srv *pair.Server) {
	if srv == nil {
		return
	}
	srv.Handle(OpEvent, s.handle)
}

// checkPermission 按本机「操作权限」自动应答：禁止就拒绝并写清是谁被拒。
func (s *Server) checkPermission() error {
	if strings.EqualFold(strings.TrimSpace(s.opPerm()), "deny") {
		return fmt.Errorf("%w：对方设备（%s）的操作权限为禁止", ErrPermissionDenied, s.name())
	}
	return nil
}

func (s *Server) handle(ctx context.Context, body json.RawMessage) (any, error) {
	if err := s.checkPermission(); err != nil {
		return nil, err
	}
	if s.svc == nil {
		return nil, fmt.Errorf("%w：本机注入服务不可用", ErrUnsupported)
	}
	var req request
	if err := json.Unmarshal(body, &req); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrInvalidArgument, err)
	}
	if len(req.Events) == 0 {
		return nil, fmt.Errorf("%w：events 为空", ErrInvalidArgument)
	}
	if len(req.Events) > maxEventsPerRequest {
		return nil, fmt.Errorf("%w：单次最多 %d 条事件（收到 %d）", ErrInvalidArgument, maxEventsPerRequest, len(req.Events))
	}
	applied := 0
	for i, ev := range req.Events {
		// 受控态：暂停（用户点了停止控制）时一律拒绝，不静默成功；
		// 3 秒无新事件算控制结束（浮窗自动隐藏）。
		if err := s.svc.allowRemote(); err != nil {
			s.log.Warn("远程控制已被本机停止，拒绝注入", "index", i, "type", ev.Type)
			return nil, fmt.Errorf("第 %d 条：%w", i, err)
		}
		if err := s.svc.Inject(ev); err != nil {
			s.log.Warn("注入事件失败", "index", i, "type", ev.Type, "err", err)
			return nil, fmt.Errorf("第 %d 条：%w", i, err)
		}
		applied++
	}
	return response{Applied: applied}, nil
}

// Client 发起方的通道调用。
type Client struct {
	ident *pair.Identity
	log   *slog.Logger
}

// NewClient 构造发起方。
func NewClient(ident *pair.Identity, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{ident: ident, log: log}
}

// Send 把一批事件发给 peer（按 maxEventsPerRequest 自动分批）。
func (c *Client) Send(ctx context.Context, peer pair.Peer, events []Event) (int, error) {
	if c == nil || c.ident == nil {
		return 0, fmt.Errorf("%w：本机身份不可用", ErrUnsupported)
	}
	if len(events) == 0 {
		return 0, fmt.Errorf("%w：events 为空", ErrInvalidArgument)
	}
	addr, err := remote.PeerAddr(peer)
	if err != nil {
		return 0, err
	}
	total := 0
	for start := 0; start < len(events); start += maxEventsPerRequest {
		end := start + maxEventsPerRequest
		if end > len(events) {
			end = len(events)
		}
		body, jerr := json.Marshal(request{Events: events[start:end]})
		if jerr != nil {
			return total, fmt.Errorf("%w：%v", ErrInvalidArgument, jerr)
		}
		resp, cerr := pair.Call(ctx, addr, c.ident, peer, pair.Request{Op: OpEvent, Body: body})
		if strings.TrimSpace(resp.Error) != "" {
			return total, remoteError(resp.Error)
		}
		if cerr != nil {
			return total, cerr
		}
		if !resp.OK {
			return total, errors.New("err.input.rejected")
		}
		var out response
		if len(resp.Body) > 0 {
			if jerr := json.Unmarshal(resp.Body, &out); jerr != nil {
				return total, fmt.Errorf("%w：响应不是合法 JSON：%v", ErrInvalidArgument, jerr)
			}
		}
		total += out.Applied
	}
	return total, nil
}

// knownRemoteErrs 对方回来的错误文本按这些错误码前缀还原，保留 errors.Is 能力。
var knownRemoteErrs = []error{
	ErrPermissionDenied,
	ErrInvalidArgument,
	ErrInjectFailed,
	ErrUnsupported,
}

// remoteError 把 Response.Error 文本还原成带错误码的 error。
func remoteError(msg string) error {
	msg = strings.TrimSpace(msg)
	for _, k := range knownRemoteErrs {
		prefix := k.Error()
		if msg == prefix {
			return k
		}
		if strings.Contains(msg, prefix) {
			// 原文可能带前缀（例如「第 0 条：err.input.permissionDenied：…」），
			// 保原文全文，只把错误码还原成可 errors.Is 的哨兵。
			return fmt.Errorf("%w：%s", k, msg)
		}
	}
	return errors.New(msg)
}
