package pair

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strings"
	"sync"
	"time"
)

// HandlerFunc 通道请求的处理函数：body 是请求里 body 字段的原文（可为空），
// 返回值序列化进响应的 body 字段。返回 error 时响应为 {ok:false,"error":...}，
// 错误文本直接带给对方 —— 只放对外可读的原因，不要放本机路径之类的细节。
type HandlerFunc func(ctx context.Context, body json.RawMessage) (any, error)

// DefaultPort 配对通道的首选监听端口（TCP，所有设备一致；mDNS 的 SRV 记录
// 广播实际端口）。首选端口被系统保留或占用时 Start 从它起向后回退到第一个
// 可绑定的端口；全部不可用再交给系统分配。
const DefaultPort = 47531

// PortFallbackSpan 从首选端口起最多尝试多少个端口（含首选）。
const PortFallbackSpan = 20

// listenWithFallback 先试 preferred（>0 时）；绑不上或 preferred<=0 时直接让
// 系统分配端口（:0），不再逐个向后扫 —— 首选端口落在系统保留段时，向后扫
// 只会把同一段保留端口白试一遍。监听地址用 ":端口"（0.0.0.0 全接口），与
// 可用性判定同一口径；实际端口一律以 listener 返回的为准。
func listenWithFallback(preferred int) (net.Listener, int, error) {
	var firstErr error
	if preferred > 0 {
		ln, err := net.Listen("tcp", fmt.Sprintf(":%d", preferred))
		if err == nil {
			return ln, listenerPort(ln), nil
		}
		firstErr = err
	}
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		if firstErr != nil {
			return nil, 0, fmt.Errorf("首选端口 %d 监听失败（%v），系统分配也失败：%w", preferred, firstErr, err)
		}
		return nil, 0, err
	}
	return ln, listenerPort(ln), nil
}

func listenerPort(ln net.Listener) int {
	if a, ok := ln.Addr().(*net.TCPAddr); ok {
		return a.Port
	}
	return 0
}

// 通道协议版本，写进 ping 响应，与 discovery 的 TXT ver 口径一致。
const ProtocolVersion = "1"

// 单条请求/响应的长度上限与读写超时。
//
// 通道一条请求就是一行 JSON。剪贴板条目（图片 base64 内联）可能十几 MB：
// 全屏 PNG 截图 13MB，base64 后 17.6MB。上限取 32MB 这个有界值。
// 超限时收发两端都要给出「条目 N 字节超过通道上限 M」的明确错误，
// 不能只回 "invalid json"。
const (
	maxLineBytes = 32 << 20
	ioTimeout    = 10 * time.Second
)

// MaxLineBytes 通道单行（一条请求 / 响应）的字节上限，供上层预检与报错用。
const MaxLineBytes = maxLineBytes

// ErrLineTooLarge 一条请求 / 响应超过通道上限。
var ErrLineTooLarge = errors.New("请求超过通道上限")

// readBoundedLine 读一行（以 '\n' 结束），超过 limit 字节时返回带字节数的错误。
func readBoundedLine(r io.Reader, limit int) ([]byte, error) {
	br := bufio.NewReaderSize(io.LimitReader(r, int64(limit)+1), 4096)
	line, err := br.ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	if len(line) > limit {
		return nil, fmt.Errorf("%w：条目 %d 字节超过通道上限 %d 字节", ErrLineTooLarge, len(line), limit)
	}
	return line, err
}

// ServerOptions 服务端构造参数。
type ServerOptions struct {
	// Name 设备显示名（ping 响应里带给对方）。
	Name string
	// Port 监听端口；0（默认）用 DefaultPort 固定端口，
	// 传负数（-1）表示由系统分配空闲端口（测试用，生产不传）。
	Port   int
	Logger *slog.Logger
	// OnReject 握手中被拒时回调（remote 地址 + 原因），供调用方/测试观察。
	// 回调在独立 goroutine 里执行，不得阻塞。
	OnReject func(remote string, err error)
}

// Server 配对通道的 TLS 服务端。
//
// 只接受公钥在 peers.json 里的客户端（VerifyPeerCertificate 拒绝未配对者），
// 握手失败立即断开并留一条点名原因 + 公钥指纹的 warn；不会让对端干等超时。
type Server struct {
	ident *Identity
	peers *Peers
	name  string
	port  int
	log   *slog.Logger

	onReject func(string, error)

	mu       sync.Mutex
	ln       net.Listener
	actual   int
	closed   bool
	handlers map[string]HandlerFunc

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup
}

// NewServer 构造服务端。身份、配对记录必传。
func NewServer(ident *Identity, peers *Peers, opts ServerOptions) (*Server, error) {
	if ident == nil {
		return nil, errors.New("缺少本机身份")
	}
	if peers == nil {
		return nil, errors.New("缺少配对记录")
	}
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	port := opts.Port
	switch {
	case port < 0:
		port = 0 // 系统分配：测试用
	case port == 0:
		port = DefaultPort
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Server{
		ident:    ident,
		peers:    peers,
		name:     opts.Name,
		port:     port,
		log:      log,
		onReject: opts.OnReject,
		handlers: map[string]HandlerFunc{},
		ctx:      ctx,
		cancel:   cancel,
	}, nil
}

// Start 监听并开始受理连接。s.port 是首选端口（小于 0 表示交给系统分配），
// 绑不上时向后回退（listenWithFallback）。
func (s *Server) Start() error {
	ln, port, err := listenWithFallback(s.port)
	if err != nil {
		return fmt.Errorf("监听配对端口 %d 失败：%w", s.port, err)
	}
	s.mu.Lock()
	s.ln = ln
	s.actual = port
	s.mu.Unlock()

	if s.port > 0 && port != s.port {
		s.log.Info("首选配对通道端口不可用，已回退", "wanted", s.port, "port", port)
	}
	s.log.Info("配对通道已启动", "port", s.Port())
	s.wg.Add(1)
	go s.acceptLoop()
	return nil
}

// Port 实际监听端口。
func (s *Server) Port() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.actual
}

// Handle 注册一个通道请求的处理函数。op 为请求里的 op 字段值。
// 注册表在 Start 之前或运行中都能改（内部加锁），同 op 以最后一次为准。
func (s *Server) Handle(op string, fn HandlerFunc) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.handlers == nil {
		s.handlers = map[string]HandlerFunc{}
	}
	s.handlers[op] = fn
}

func (s *Server) handler(op string) (HandlerFunc, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn, ok := s.handlers[op]
	return fn, ok
}

// Addr 实际监听地址（端口）。
func (s *Server) Addr() string {
	return fmt.Sprintf(":%d", s.Port())
}

// Close 停止监听并等待已受理的连接结束。
func (s *Server) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	ln := s.ln
	s.mu.Unlock()

	s.cancel()
	var err error
	if ln != nil {
		err = ln.Close()
	}
	s.wg.Wait()
	return err
}

func (s *Server) acceptLoop() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			s.mu.Lock()
			closed := s.closed
			s.mu.Unlock()
			if closed {
				return
			}
			// 单个 accept 失败（例如对端复位）不该停掉整个服务端。
			s.log.Warn("接受连接失败", "err", err)
			continue
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.serveConn(conn)
		}()
	}
}

// serveConn 处理一条连接：先 TLS 握手（含配对公钥校验），再读一条 JSON 请求。
func (s *Server) serveConn(raw net.Conn) {
	defer raw.Close()

	cfg, err := serverTLSConfig(s.ident, s.peers)
	if err != nil {
		s.log.Error("构造服务端 TLS 配置失败", "err", err)
		return
	}
	tc := tls.Server(raw, cfg)

	hctx, cancel := context.WithTimeout(s.ctx, ioTimeout)
	defer cancel()
	if err := tc.HandshakeContext(hctx); err != nil {
		s.reject(raw.RemoteAddr().String(), err)
		return
	}
	defer tc.Close()

	_ = tc.SetDeadline(time.Now().Add(ioTimeout))
	line, err := readBoundedLine(tc, maxLineBytes)
	if err != nil && !errors.Is(err, io.EOF) {
		if errors.Is(err, ErrLineTooLarge) {
			s.log.Warn("请求超过通道上限", "remote", raw.RemoteAddr().String(), "err", err)
			s.writeResponse(tc, Response{Error: err.Error()})
			return
		}
		s.log.Warn("读取请求失败", "remote", raw.RemoteAddr().String(), "err", err)
		return
	}
	if len(strings.TrimSpace(string(line))) == 0 {
		return
	}

	var req Request
	if err := json.Unmarshal(line, &req); err != nil {
		s.log.Warn("请求不是合法 JSON", "remote", raw.RemoteAddr().String(), "err", err)
		s.writeResponse(tc, Response{Error: "invalid json"})
		return
	}
	switch req.Op {
	case "ping":
		s.writeResponse(tc, Response{OK: true, ID: s.ident.ID, Name: s.name, Ver: ProtocolVersion})
	case OpIdentify:
		// 身份查询打到了可信通道端口（对端的存活探测会把 peers.json 记录的
		// trust 端口当作候选端口先试一次）：这里按 identify 口径回本机身份，
		// 只读、不改任何状态。TLS 握手已经用 serverTLSConfig 校验过客户端
		// 公钥在 peers.json 里，所以只回身份不泄露额外信息。
		// 回 TrustPort 让对端知道可信通道实际端口；PairPort 不在这里给
		// （Server 不持有配对端口），对端拿不到时会用候选端口继续校验。
		s.writeResponse(tc, Response{
			OK:        true,
			ID:        s.ident.ID,
			Name:      s.name,
			Ver:       ProtocolVersion,
			PubKey:    encodePub(s.ident.PublicKey),
			TrustPort: s.Port(),
		})
	default:
		fn, ok := s.handler(req.Op)
		if !ok {
			s.log.Warn("未知请求", "remote", raw.RemoteAddr().String(), "op", req.Op)
			s.writeResponse(tc, Response{Error: "unknown op: " + req.Op})
			return
		}
		// 处理函数在连接 goroutine 里跑：单条连接一条请求，慢处理不会阻塞别的连接。
		out, herr := fn(hctx, req.Body)
		if herr != nil {
			s.log.Warn("通道请求处理失败", "op", req.Op, "err", herr)
			s.writeResponse(tc, Response{Error: herr.Error()})
			return
		}
		body, merr := json.Marshal(out)
		if merr != nil {
			s.log.Warn("序列化响应失败", "op", req.Op, "err", merr)
			s.writeResponse(tc, Response{Error: "marshal response failed"})
			return
		}
		s.writeResponse(tc, Response{OK: true, Body: body})
	}
}

// reject 记录并回调一次拒绝（握手失败，原因里带错误码与公钥指纹）。
func (s *Server) reject(remote string, err error) {
	s.log.Warn("配对通道握手被拒，连接断开", "remote", remote, "err", err)
	if s.onReject != nil {
		go s.onReject(remote, err)
	}
}

func (s *Server) writeResponse(conn *tls.Conn, resp Response) {
	_ = conn.SetWriteDeadline(time.Now().Add(ioTimeout))
	if _, err := conn.Write(append(mustJSON(resp), '\n')); err != nil {
		s.log.Warn("写响应失败", "err", err)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte(`{"ok":false,"error":"marshal failed"}`)
	}
	return b
}

// Request 一条通道请求。Body 是 op 对应的负载（可为空）。
type Request struct {
	Op   string          `json:"op"`
	Body json.RawMessage `json:"body,omitempty"`
}

// Response ping 的响应（一行 JSON）。
type Response struct {
	OK    bool            `json:"ok"`
	ID    string          `json:"id,omitempty"`
	Name  string          `json:"name,omitempty"`
	Ver   string          `json:"ver,omitempty"`
	Body  json.RawMessage `json:"body,omitempty"`
	Error string          `json:"error,omitempty"`
	// PubKey / TrustPort：identify 应答时带上（应答方身份公钥与可信通道端口）。
	PubKey    string `json:"pubKey,omitempty"`
	TrustPort int    `json:"trustPort,omitempty"`
}

// PingResult ping 成功时对方返回的身份信息。
type PingResult struct {
	ID   string
	Name string
	Ver  string
}

// Ping 作为客户端连向 addr（host:port），核对服务端证书公钥与 peer 的配对记录
// 一致，然后发一条 ping 并读回响应。
//
// 返回的错误分三类：服务端拒绝握手（对端没配对 / 我们不在它的配对表里）、
// 服务端公钥与配对记录不一致（ErrPeerKeyMismatch）、协议错误。
func Ping(ctx context.Context, addr string, ident *Identity, peer Peer) (PingResult, error) {
	if ident == nil {
		return PingResult{}, errors.New("缺少本机身份")
	}
	cfg, err := clientTLSConfig(ident, peer)
	if err != nil {
		return PingResult{}, err
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: ioTimeout}, Config: cfg}

	dctx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	conn, err := d.DialContext(dctx, "tcp", addr)
	if err != nil {
		return PingResult{}, fmt.Errorf("连接 %s 失败：%w", addr, err)
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(ioTimeout))
	if _, err := conn.Write(append(mustJSON(Request{Op: "ping"}), '\n')); err != nil {
		return PingResult{}, fmt.Errorf("发送 ping 失败：%w", err)
	}

	line, err := bufio.NewReaderSize(io.LimitReader(conn, maxLineBytes), 4096).ReadBytes('\n')
	if err != nil {
		return PingResult{}, fmt.Errorf("读取 ping 响应失败：%w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return PingResult{}, fmt.Errorf("ping 响应不是合法 JSON：%w", err)
	}
	if !resp.OK {
		return PingResult{}, fmt.Errorf("对方拒绝请求：%s", resp.Error)
	}
	return PingResult{ID: resp.ID, Name: resp.Name, Ver: resp.Ver}, nil
}

// Call 作为客户端连向 addr（host:port），核对服务端证书公钥与 peer 的配对记录
// 一致，然后发一条请求并读回响应。返回的 Response.OK 为 false 时 error 非空
// （对端明确拒绝），此时 Body 无意义。
//
// 与 Ping 同一套 TLS 与超时规则；Ping 保留为便捷封装。
func Call(ctx context.Context, addr string, ident *Identity, peer Peer, req Request) (Response, error) {
	if ident == nil {
		return Response{}, errors.New("缺少本机身份")
	}
	cfg, err := clientTLSConfig(ident, peer)
	if err != nil {
		return Response{}, err
	}
	d := tls.Dialer{NetDialer: &net.Dialer{Timeout: ioTimeout}, Config: cfg}

	// 出站优先按「已通过身份校验的发现列表」解析最新 host:实际端口；
	// 发现里没有才回退配对记录里保存的地址。
	addr = resolveAddrByPeer(addr, peer)

	dctx, cancel := context.WithTimeout(ctx, ioTimeout)
	defer cancel()
	conn, err := d.DialContext(dctx, "tcp", addr)
	if err != nil {
		return Response{}, fmt.Errorf("连接 %s 失败：%w", addr, err)
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(ioTimeout))
	payload := append(mustJSON(req), '\n')
	if len(payload) > maxLineBytes {
		// 发送前先自查：超限就别发出去让对方解出 "invalid json"。
		return Response{}, fmt.Errorf("%w：请求 %d 字节超过通道上限 %d 字节", ErrLineTooLarge, len(payload), maxLineBytes)
	}
	if _, err := conn.Write(payload); err != nil {
		return Response{}, fmt.Errorf("发送请求失败：%w", err)
	}

	line, err := readBoundedLine(conn, maxLineBytes)
	if err != nil {
		return Response{}, fmt.Errorf("读取响应失败：%w", err)
	}
	var resp Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return Response{}, fmt.Errorf("响应不是合法 JSON：%w", err)
	}
	if !resp.OK {
		return resp, fmt.Errorf("对方拒绝请求：%s", resp.Error)
	}
	return resp, nil
}
