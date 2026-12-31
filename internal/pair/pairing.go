package pair

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/big"
	"net"
	"strconv"
	"sync"
	"time"
)

// 配对（一次性文本码）。
//
// 流程：A 调 StartPairing 生成 6 位数字码并在本机界面展示（默认 5 分钟有效、
// 用完即废）；B 输入该码 + 在 discovery 里选中 A，向 A 的配对端口发起请求；
// A 校验码通过后把 B 写进自己的 peers.json 并回自己的 id/name/公钥；B 收到
// 后把 A 写进自己的 peers.json。
//
// 身份证明靠 TLS 客户端证书：双方都用自己身份的 Ed25519 密钥签出自签证书，
// 握手时客户端出示证书并证明持有私钥（CertificateVerify），服务端从对端证书
// 里取公钥，不去信请求体里自报的公钥。两端在配对前互不认识，所以客户端这次
// 不做证书链校验（TOFU）：配对码由人从 A 的界面转到 B，是这次配对的信任来源。
//
// 配对走单独端口（DefaultPairingPort）：可信通道端口在 TLS 握手阶段就拒绝
// 未配对客户端，配对请求恰恰来自还没配对的设备，只能分开口子。

// DefaultPairingPort 配对端口（TCP）。与可信通道端口（DefaultPort）分开。
const DefaultPairingPort = 47532

// PairTTL 配对码默认有效期。
const PairTTL = 5 * time.Minute

// 配对错误码（对外即 err.pair.<名>）。
var (
	ErrBadCode     = errors.New("err.pair.badCode")
	ErrCodeExpired = errors.New("err.pair.codeExpired")
	ErrCodeUsed    = errors.New("err.pair.codeUsed")
	ErrPairDial    = errors.New("err.pair.dialFailed")
	ErrPairRemote  = errors.New("err.pair.remoteError")
	// ErrPairPermissionDenied 本机「操作权限 = 禁止」时拒收自动信任握手。
	ErrPairPermissionDenied = errors.New("err.pair.permissionDenied")
)

// pairingRequest 一行 JSON 配对请求。公钥由 TLS 客户端证书承载；
// 请求体带 code、本机 id、本机显示名。
type pairingRequest struct {
	Op   string `json:"op"`
	Code string `json:"code"`
	ID   string `json:"id"`
	Name string `json:"name"`
	// TrustPort 发起方可信通道的实际监听端口（对端据此记地址）。
	TrustPort int `json:"trustPort,omitempty"`
	// PairPort 发起方配对端口的实际监听端口（对端据此记进 peers.json，供存活探测）。
	PairPort int `json:"pairPort,omitempty"`
}

// pairingResponse 一行 JSON 配对响应。
type pairingResponse struct {
	OK     bool   `json:"ok"`
	Code   string `json:"code,omitempty"`
	Error  string `json:"error,omitempty"`
	ID     string `json:"id,omitempty"`
	Name   string `json:"name,omitempty"`
	PubKey string `json:"pubKey,omitempty"`
	// TrustPort 应答方可信通道的实际监听端口。
	TrustPort int `json:"trustPort,omitempty"`
	// PairPort 应答方配对端口的实际监听端口（identify 用）。
	PairPort int `json:"pairPort,omitempty"`
	// Ver 协议版本（identify 用）。
	Ver string `json:"ver,omitempty"`
}

// PairingOptions 构造选项。
type PairingOptions struct {
	// Name 本机显示名（回给对端，写进对端 peers.json）。
	Name string
	// Port 0 = DefaultPairingPort（绑不上会自动向后回退）；-1 = 系统分配（仅测试用）。
	Port int
	// TrustPort 本机可信通道的实际监听端口（随配对响应告诉对方，对方据此记地址）。
	TrustPort int
	// Now 时钟（测试可注入；nil 用 time.Now）。
	Now func() time.Time
	// Logger nil 用 slog.Default()。
	Logger *slog.Logger
	// OpPerm 本机操作权限读取函数（返回 "allow" / "deny"）；nil 视为 allow。
	// 禁止时连同自动信任握手（trust）也拒收，不往 peers.json 写记录。
	OpPerm func() string
}

// Pairing 配对服务端：持有本机待用的一次性配对码并监听配对端口。
type Pairing struct {
	ident  *Identity
	peers  *Peers
	name   string
	port   int
	trust  int // 可信通道实际端口（写进配对响应）
	now    func() time.Time
	logger *slog.Logger
	opPerm func() string

	mu       sync.Mutex
	code     string // 当前待用的码（"" 表示没有待用码）
	expires  time.Time
	usedCode string // 最近一次用掉的码（再拿来报「已使用」）
	ln       net.Listener
	closed   bool
	wg       sync.WaitGroup
}

// NewPairing 构造配对服务端（未监听，需调 Start）。
func NewPairing(ident *Identity, peers *Peers, opts PairingOptions) *Pairing {
	p := &Pairing{
		ident:  ident,
		peers:  peers,
		name:   opts.Name,
		port:   opts.Port,
		trust:  opts.TrustPort,
		now:    opts.Now,
		logger: opts.Logger,
		opPerm: opts.OpPerm,
	}
	if p.now == nil {
		p.now = time.Now
	}
	if p.logger == nil {
		p.logger = slog.Default()
	}
	return p
}

// Start 开始监听（幂等：已监听直接返回）。端口绑不上时向后回退。
func (p *Pairing) Start() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		return nil
	}
	preferred := p.port
	if preferred == 0 {
		preferred = DefaultPairingPort
	}
	ln, port, err := listenWithFallback(preferred)
	if err != nil {
		return fmt.Errorf("配对端口监听失败：%w", err)
	}
	p.ln = ln
	if p.port >= 0 && p.port != 0 && port != p.port {
		p.logger.Info("首选配对端口不可用，已回退", "wanted", p.port, "port", port)
	}
	p.wg.Add(1)
	go p.acceptLoop(ln)
	return nil
}

// Port 实际监听端口（Start 之后才有意义）。
func (p *Pairing) Port() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln == nil {
		return 0
	}
	return p.ln.Addr().(*net.TCPAddr).Port
}

// SetTrustPort 设置本机可信通道的实际监听端口（Start 之前调；随配对响应
// 告诉对方，对方据此写进它那份 peers.json）。
func (p *Pairing) SetTrustPort(port int) {
	p.mu.Lock()
	p.trust = port
	p.mu.Unlock()
}

// Close 停止监听并等连接处理收尾。
func (p *Pairing) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	ln := p.ln
	p.ln = nil
	p.mu.Unlock()
	var err error
	if ln != nil {
		err = ln.Close()
	}
	p.wg.Wait()
	return err
}

func (p *Pairing) acceptLoop(ln net.Listener) {
	defer p.wg.Done()
	for {
		conn, err := ln.Accept()
		if err != nil {
			p.mu.Lock()
			closed := p.closed
			p.mu.Unlock()
			if closed || errors.Is(err, net.ErrClosed) {
				return
			}
			p.logger.Warn("配对端口 accept 失败", "err", err)
			return
		}
		p.wg.Add(1)
		go func() {
			defer p.wg.Done()
			p.serveConn(conn)
		}()
	}
}

// serveConn 处理一条配对连接：TLS 握手（任意客户端证书，只验持有私钥）→
// 读一行请求 → 校验码 → 成功则把对方写进 peers.json 并回自己的信息。
func (p *Pairing) serveConn(raw net.Conn) {
	defer raw.Close()
	cert, err := selfSignedCert(p.ident, p.now())
	if err != nil {
		p.logger.Warn("配对服务端生成证书失败", "err", err)
		return
	}
	cfg := &tls.Config{
		Certificates: []tls.Certificate{cert},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS13,
	}
	tc := tls.Server(raw, cfg)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		p.logger.Warn("配对握手失败", "err", err)
		return
	}
	st := tc.ConnectionState()
	if len(st.PeerCertificates) == 0 {
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "no client certificate"})
		return
	}
	pub, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "unsupported client key type"})
		return
	}

	var req pairingRequest
	dec := json.NewDecoder(io.LimitReader(tc, 64<<10))
	if err := dec.Decode(&req); err != nil {
		p.logger.Warn("配对请求不是合法 JSON", "err", err)
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "invalid json"})
		return
	}
	if req.Op == OpIdentify {
		// 身份查询：只读，不改 peers.json，也不需要配对码。
		p.writeResp(tc, p.identifyResponse())
		return
	}
	if req.Op != "pair" && req.Op != OpTrust {
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "unknown op: " + req.Op})
		return
	}
	if req.Op == OpTrust {
		// 自动信任握手：不校验配对码，公钥以 TLS 客户端证书为准。
		p.serveTrust(tc, raw, pub, req)
		return
	}
	// 本机「操作权限 = 禁止」是总闸：配对码入口虽已从界面移除，这条分发仍在
	// 监听，同样不许它改本机 peers.json。
	if p.opPerm != nil && p.opPerm() == "deny" {
		p.logger.Warn("配对被拒：本机操作权限为禁止", "op", "pair", "peerName", req.Name)
		p.writeResp(tc, pairingResponse{Code: ErrPairPermissionDenied.Error(), Error: ErrPairPermissionDenied.Error()})
		return
	}
	if err := p.checkCode(req.Code); err != nil {
		p.logger.Warn("配对码校验失败", "reason", err.Error(), "peerName", req.Name)
		p.writeResp(tc, pairingResponse{Code: err.Error(), Error: err.Error()})
		return
	}
	if req.ID == "" || req.Name == "" {
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "missing id or name"})
		return
	}

	// 成功：先写本机 peers.json，写成了再回对方（写失败不消耗码）。
	host, _, splitErr := net.SplitHostPort(raw.RemoteAddr().String())
	addr := ""
	if splitErr == nil {
		port := DefaultPort
		if req.TrustPort > 0 {
			port = req.TrustPort
		}
		addr = net.JoinHostPort(host, strconv.Itoa(port))
	}
	peer := Peer{
		ID:       req.ID,
		Name:     req.Name,
		PubKey:   base64.StdEncoding.EncodeToString(pub),
		Addr:     addr,
		PairPort: p.Port(),
	}
	if err := p.peers.Add(peer); err != nil {
		p.logger.Warn("配对写入 peers.json 失败", "err", err)
		p.writeResp(tc, pairingResponse{Code: ErrPairRemote.Error(), Error: err.Error()})
		return
	}
	p.consumeCode()
	p.logger.Info("配对成功", "peer", req.Name, "peerID", req.ID)

	p.writeResp(tc, pairingResponse{
		OK:        true,
		ID:        p.ident.ID,
		Name:      p.name,
		PubKey:    base64.StdEncoding.EncodeToString(p.ident.PublicKey),
		TrustPort: p.trust,
		PairPort:  p.Port(),
	})
}

func (p *Pairing) writeResp(conn *tls.Conn, resp pairingResponse) {
	b, err := json.Marshal(resp)
	if err != nil {
		return
	}
	_, _ = conn.Write(append(b, '\n'))
}

// StartPairing 生成一个新的 6 位数字码（旧码立即作废），返回码与到期时间。
func (p *Pairing) StartPairing(ttl time.Duration) (string, time.Time, error) {
	if ttl <= 0 {
		ttl = PairTTL
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", time.Time{}, fmt.Errorf("生成配对码失败：%w", err)
	}
	code := fmt.Sprintf("%06d", n.Int64())
	exp := p.now().Add(ttl)
	p.mu.Lock()
	p.code = code
	p.expires = exp
	p.usedCode = ""
	p.mu.Unlock()
	return code, exp, nil
}

// checkCode 校验配对码：错误 / 过期 / 已使用 分别给不同错误码。
func (p *Pairing) checkCode(code string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.usedCode != "" && code == p.usedCode {
		return ErrCodeUsed
	}
	if p.code == "" || code != p.code {
		return ErrBadCode
	}
	if p.now().After(p.expires) {
		return ErrCodeExpired
	}
	return nil
}

// consumeCode 消费掉当前码（一次性）。
func (p *Pairing) consumeCode() {
	p.mu.Lock()
	p.usedCode = p.code
	p.code = ""
	p.mu.Unlock()
}

// PairWithCode 在 B 侧发起配对：连 host 的配对端口（DefaultPairingPort），
// 出示 code 与本机身份，成功后把 A 写进本机 peers.json 并返回 A 的记录。
//
// 对端公钥以 TLS 服务端证书里的公钥为准（响应里的公钥与证书不一致时拒绝，
// 避免响应被掉包）。
func PairWithCode(ctx context.Context, host string, ident *Identity, peers *Peers, code string, name string) (Peer, error) {
	return PairAt(ctx, net.JoinHostPort(host, strconv.Itoa(DefaultPairingPort)), ident, peers, code, name)
}

// PairAt 与 PairWithCode 相同，但直接指定对端配对地址（host:port，测试用）。
func PairAt(ctx context.Context, addr string, ident *Identity, peers *Peers, code string, name string) (Peer, error) {
	return PairAtWithPort(ctx, addr, ident, peers, code, name, 0)
}

// PairAtWithPort 同 PairAt，并告诉对方「本机可信通道实际监听端口」（随请求
// 上行，对方据此写进它那份 peers.json；0 表示默认端口）。
func PairAtWithPort(ctx context.Context, addr string, ident *Identity, peers *Peers, code string, name string, localTrustPort int) (Peer, error) {
	if code == "" {
		return Peer{}, ErrBadCode
	}
	cert, err := selfSignedCert(ident, time.Now())
	if err != nil {
		return Peer{}, fmt.Errorf("客户端生成证书失败：%w", err)
	}
	host, _, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return Peer{}, fmt.Errorf("%w: 配对地址不合法：%v", ErrPairDial, splitErr)
	}
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config: &tls.Config{
			Certificates: []tls.Certificate{cert},
			// 配对前互不认识：这里不校验证书链（TOFU），配对码是信任来源。
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS13,
		},
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Peer{}, fmt.Errorf("%w: %v", ErrPairDial, err)
	}
	defer conn.Close()
	tc := conn.(*tls.Conn)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))

	st := tc.ConnectionState()
	if len(st.PeerCertificates) == 0 {
		return Peer{}, fmt.Errorf("%w: 对端没有出示证书", ErrPairRemote)
	}
	pub, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return Peer{}, fmt.Errorf("%w: 对端证书公钥类型不支持", ErrPairRemote)
	}

	req := pairingRequest{Op: "pair", Code: code, ID: ident.ID, Name: name, TrustPort: localTrustPort}
	b, err := json.Marshal(req)
	if err != nil {
		return Peer{}, err
	}
	if _, err := tc.Write(append(b, '\n')); err != nil {
		return Peer{}, fmt.Errorf("%w: 发送请求失败：%v", ErrPairDial, err)
	}
	var resp pairingResponse
	dec := json.NewDecoder(io.LimitReader(tc, 64<<10))
	if err := dec.Decode(&resp); err != nil {
		return Peer{}, fmt.Errorf("%w: 读响应失败：%v", ErrPairRemote, err)
	}
	if !resp.OK {
		switch resp.Code {
		case ErrCodeExpired.Error():
			return Peer{}, ErrCodeExpired
		case ErrCodeUsed.Error():
			return Peer{}, ErrCodeUsed
		case ErrBadCode.Error():
			return Peer{}, ErrBadCode
		case ErrPairPermissionDenied.Error():
			return Peer{}, ErrPairPermissionDenied
		default:
			return Peer{}, fmt.Errorf("%w: %s", ErrPairRemote, resp.Error)
		}
	}
	if resp.PubKey != "" && resp.PubKey != base64.StdEncoding.EncodeToString(pub) {
		return Peer{}, fmt.Errorf("%w: 响应公钥与证书不一致", ErrPairRemote)
	}
	if resp.ID == "" || resp.Name == "" {
		return Peer{}, fmt.Errorf("%w: 响应缺 id 或 name", ErrPairRemote)
	}

	trustPort := DefaultPort
	if resp.TrustPort > 0 {
		trustPort = resp.TrustPort
	}
	peer := Peer{
		ID:       resp.ID,
		Name:     resp.Name,
		PubKey:   base64.StdEncoding.EncodeToString(pub),
		Addr:     net.JoinHostPort(host, strconv.Itoa(trustPort)),
		PairPort: resp.PairPort,
	}
	if err := peers.Add(peer); err != nil {
		return Peer{}, fmt.Errorf("写入 peers.json 失败：%w", err)
	}
	return peer, nil
}
