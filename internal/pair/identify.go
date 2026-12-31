package pair

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"
)

// OpIdentify 身份查询：广播只是线索，使用前用它向对方核对 id 与协议版本。
// 走配对端口（接受任意自签客户端证书、只读不改 peers.json）。
const OpIdentify = "identify"

// IdentifyResult 对方身份查询的应答。
type IdentifyResult struct {
	ID        string
	Name      string
	Ver       string
	TrustPort int // 对方可信通道实际监听端口
	PairPort  int // 对方配对端口实际监听端口
	Addr      string
}

// ErrIdentifyMismatch 发现记录与对方应答的身份不一致（id / 版本 / 公钥）。
var ErrIdentifyMismatch = errors.New("err.pair.identifyMismatch")

// Identify 向 addr（host:pairport）发起一次身份查询，返回对方 id / 版本 / 实际端口。
// 自签证书、不做链校验；应答里的 id 必须等于 wantID、协议版本必须与
// ProtocolVersion 兼容，否则返回 ErrIdentifyMismatch。
func Identify(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error) {
	if ident == nil {
		return IdentifyResult{}, errors.New("缺少本机身份")
	}
	cert, err := selfSignedCert(ident, time.Now())
	if err != nil {
		return IdentifyResult{}, fmt.Errorf("客户端生成证书失败：%w", err)
	}
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 5 * time.Second},
		Config: &tls.Config{
			Certificates:       []tls.Certificate{cert},
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS13,
		},
	}
	dctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(dctx, "tcp", addr)
	if err != nil {
		return IdentifyResult{}, fmt.Errorf("%w: %v", ErrPairDial, err)
	}
	defer conn.Close()
	tc := conn.(*tls.Conn)
	_ = tc.SetDeadline(time.Now().Add(5 * time.Second))
	if err := tc.Handshake(); err != nil {
		return IdentifyResult{}, fmt.Errorf("%w: 握手失败：%v", ErrPairDial, err)
	}
	st := tc.ConnectionState()
	if len(st.PeerCertificates) == 0 {
		return IdentifyResult{}, fmt.Errorf("%w: 对方没有出示证书", ErrIdentifyMismatch)
	}
	certPub, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return IdentifyResult{}, fmt.Errorf("%w: 对方证书公钥类型不支持", ErrIdentifyMismatch)
	}

	req := pairingRequest{Op: OpIdentify, ID: ident.ID, Name: ""}
	b, _ := json.Marshal(req)
	if _, err := tc.Write(append(b, '\n')); err != nil {
		return IdentifyResult{}, fmt.Errorf("%w: 发送请求失败：%v", ErrPairDial, err)
	}
	var resp pairingResponse
	if err := json.NewDecoder(io.LimitReader(tc, 64<<10)).Decode(&resp); err != nil {
		return IdentifyResult{}, fmt.Errorf("%w: 读响应失败：%v", ErrPairRemote, err)
	}
	if !resp.OK {
		return IdentifyResult{}, fmt.Errorf("%w: 对方回绝：%s", ErrIdentifyMismatch, resp.Error)
	}
	if resp.PubKey != "" && resp.PubKey != encodePub(certPub) {
		return IdentifyResult{}, fmt.Errorf("%w: 应答公钥与证书不一致", ErrIdentifyMismatch)
	}
	if resp.ID == "" || resp.ID != wantID || resp.ID == ident.ID {
		return IdentifyResult{}, fmt.Errorf("%w: 广播 id=%s 应答 id=%s", ErrIdentifyMismatch, wantID, resp.ID)
	}
	if resp.Ver != ProtocolVersion {
		return IdentifyResult{}, fmt.Errorf("%w: 协议版本不符（对方 %s，本机 %s）", ErrIdentifyMismatch, resp.Ver, ProtocolVersion)
	}
	return IdentifyResult{
		ID:        resp.ID,
		Name:      resp.Name,
		Ver:       resp.Ver,
		TrustPort: resp.TrustPort,
		PairPort:  resp.PairPort,
		Addr:      addr,
	}, nil
}

func encodePub(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

func pubKeyB64(pub ed25519.PublicKey) string {
	return base64.StdEncoding.EncodeToString(pub)
}

// remoteIdentity 身份查询的应答字段（服务端填）。
func (p *Pairing) identifyResponse() pairingResponse {
	pp := p.Port()
	tp := p.trust
	if tp <= 0 {
		tp = DefaultPort
	}
	return pairingResponse{
		OK:        true,
		Code:      OpIdentify,
		ID:        p.ident.ID,
		Name:      p.name,
		Ver:       ProtocolVersion,
		PubKey:    pubKeyB64(p.ident.PublicKey),
		TrustPort: tp,
		PairPort:  pp,
	}
}

// ── 身份校验器 ─────────────────────────────────────────────

// Verifier 把「广播」变成「可信的发现条目」：广播只当线索，第一次见到某台
// 设备时异步向它的配对端口发 identify，id / 协议版本 / 公钥都对上才放行。
// Verify 结果的缓存时间 ttl 内直接放行；校验失败 failTTL 内不放行也不重试。
type Verifier struct {
	ident  *Identity
	log    *slog.Logger
	ttl    time.Duration
	failTTL time.Duration
	now    func() time.Time

	mu      sync.Mutex
	ok      map[string]verifiedEntry
	pending map[string]bool
	failed  map[string]time.Time
}

type verifiedEntry struct {
	host     string
	port     int // 可信通道实际端口（identify 应答）
	pairPort int
	at       time.Time
}

// NewVerifier 构造校验器。ident 必须非空。
func NewVerifier(ident *Identity, log *slog.Logger) *Verifier {
	if log == nil {
		log = slog.Default()
	}
	return &Verifier{
		ident: ident, log: log,
		ttl: 60 * time.Second, failTTL: 5 * time.Second, now: time.Now,
		ok: map[string]verifiedEntry{}, pending: map[string]bool{}, failed: map[string]time.Time{},
	}
}

// Allow 判断一条发现记录能否进设备表。首次见到或缓存过期时启动一次后台校验，
// 本次返回 false；校验通过后下一轮 mDNS 记录（或 Probe）再进来就放行。
func (v *Verifier) Allow(id, addr string, port, pairPort int) bool {
	if v == nil || v.ident == nil {
		return true
	}
	if id == "" || addr == "" || id == v.ident.ID {
		return false
	}
	if pairPort <= 0 {
		return false // 没有配对端口无法校验身份，宁可不用
	}
	now := v.now()
	v.mu.Lock()
	if e, ok := v.ok[id]; ok && now.Sub(e.at) < v.ttl && (e.host == addr || e.port > 0) {
		v.mu.Unlock()
		return true
	}
	if v.pending[id] {
		v.mu.Unlock()
		return false
	}
	if t, ok := v.failed[id]; ok && now.Sub(t) < v.failTTL {
		v.mu.Unlock()
		return false
	}
	v.pending[id] = true
	v.mu.Unlock()

	go func(target string, wantID string, pport int) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		res, err := Identify(ctx, target, wantID, v.ident)
		v.mu.Lock()
		delete(v.pending, id)
		if err != nil {
			v.failed[id] = v.now()
			v.mu.Unlock()
			if errors.Is(err, ErrIdentifyMismatch) {
				v.log.Warn("发现条目已丢弃：身份校验不符", "peerID", wantID, "addr", target, "err", err)
			} else {
				v.log.Debug("发现条目身份校验未通过，稍后重试", "peerID", wantID, "addr", target, "err", err)
			}
			return
		}
		// identify 返回的实际端口才是权威值；对方没报时退回广播里的。
		tp := res.TrustPort
		if tp <= 0 {
			tp = port
		}
		pp := res.PairPort
		if pp <= 0 {
			pp = pport
		}
		v.ok[id] = verifiedEntry{host: addr, port: tp, pairPort: pp, at: v.now()}
		v.mu.Unlock()
		v.log.Info("身份校验通过", "peer", res.Name, "peerID", id, "addr", addr, "trustPort", tp, "pairPort", pp)
	}(net.JoinHostPort(addr, strconv.Itoa(pairPort)), id, pairPort)

	return false
}

// Lookup 已校验设备的最新 host + 可信通道实际端口（出站连接优先用它）。
func (v *Verifier) Lookup(id string) (string, int, bool) {
	if v == nil {
		return "", 0, false
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	e, ok := v.ok[id]
	if !ok || v.now().Sub(e.at) >= v.ttl || e.host == "" || e.port <= 0 {
		return "", 0, false
	}
	return e.host, e.port, true
}

// PairPort 已校验设备的配对端口（实际值，不是默认常量）。
func (v *Verifier) PairPort(id string) int {
	if v == nil {
		return 0
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if e, ok := v.ok[id]; ok && v.now().Sub(e.at) < v.ttl {
		return e.pairPort
	}
	return 0
}

// 包级解析器：main 启动时把 Verifier.Lookup 设进来，出站连接（pair.Call、
// 文件发送、剪贴板同步）优先按「已校验发现列表」解析目标地址，找不到再回退
// 到 peers.json 里保存的地址。
var (
	resolverMu   sync.RWMutex
	resolver     func(id string) (string, int, bool)
)

// SetDiscoveryResolver 设置出站地址解析器（nil 关闭）。
func SetDiscoveryResolver(fn func(id string) (string, int, bool)) {
	resolverMu.Lock()
	resolver = fn
	resolverMu.Unlock()
}

// ResolveTrustAddr 返回连接该设备可信通道应使用的地址：已校验发现列表里的
// 最新 host:实际端口优先，没有则回退 peers.json 里保存的 p.Addr。
func ResolveTrustAddr(p Peer) string {
	resolverMu.RLock()
	fn := resolver
	resolverMu.RUnlock()
	if fn != nil && p.ID != "" {
		if host, port, ok := fn(p.ID); ok && host != "" && port > 0 {
			return net.JoinHostPort(host, strconv.Itoa(port))
		}
	}
	raw := p.Addr
	if raw == "" {
		return ""
	}
	if _, _, err := net.SplitHostPort(raw); err == nil {
		return raw
	}
	return net.JoinHostPort(raw, strconv.Itoa(DefaultPort))
}

// resolveAddrByPeer 供 pair.Call 内部使用：给定了 peer 时按上面的口径重解析，
// 但只在 peer.ID 非空且解析到结果时才替换调用方传入的 addr。
func resolveAddrByPeer(addr string, p Peer) string {
	if p.ID == "" {
		return addr
	}
	if got := ResolveTrustAddr(Peer{ID: p.ID}); got != "" && got != net.JoinHostPort("", strconv.Itoa(DefaultPort)) {
		if _, _, ok := splitHostPortOK(got); ok {
			return got
		}
	}
	return addr
}

func splitHostPortOK(a string) (string, int, bool) {
	h, p, err := net.SplitHostPort(a)
	if err != nil {
		return "", 0, false
	}
	n, err := strconv.Atoi(p)
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return h, n, true
}
