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
	"strings"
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
	// PubKey 对方证书里的公钥（base64）。已配对设备用它做身份锚：与
	// peers.json 里记的公钥不符即视为冒充。
	PubKey string
}

// ErrIdentifyMismatch 发现记录与对方应答的身份不一致（id / 版本 / 公钥）。
var ErrIdentifyMismatch = errors.New("err.pair.identifyMismatch")

// ErrIdentifyUnsupported 对方不认 identify（旧版本回 "unknown op"）。
// 调用方据此降级为旧行为放行，而不是把旧版本设备永久踢出发现列表。
var ErrIdentifyUnsupported = errors.New("err.pair.identifyUnsupported")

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
		// 旧版本没有 identify 这个 op：回 "unknown op"。这不是身份不符，而是
		// 「对方还不会答」，单独成一个错误让调用方降级放行。
		if strings.Contains(resp.Error, "unknown op") {
			return IdentifyResult{}, fmt.Errorf("%w: %s", ErrIdentifyUnsupported, resp.Error)
		}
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
		PubKey:    encodePub(certPub),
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
	ident   *Identity
	peers   *Peers // 已配对记录：已知 id 的公钥是身份锚（nil = 没有记录可用）
	log     *slog.Logger
	ttl     time.Duration
	failTTL time.Duration
	now     func() time.Time

	mu      sync.Mutex
	ok      map[string]verifiedEntry
	pending map[string]bool
	failed  map[string]time.Time
	// failLogged 校验失败冷却期的日志限频：同一 id 每 failLogGap 最多一条。
	failLogged map[string]time.Time
}

// failLogGap 同一台设备「校验失败冷却中」日志的限频窗口。冷却期（failTTL）
// 内每次 Allow 都会静默返回 false，没有这条限频日志就完全看不出校验在失败。
const failLogGap = time.Minute

// verifiedEntry 一条已放行的发现记录。host/advPort/pairPort 是广播里的线索：
// 缓存命中要求三者与本次广播完全一致（换地址 / 换端口要重新校验，旧条不能当
// 放行凭据）；trustPort 是校验后得到的可信通道实际端口。
type verifiedEntry struct {
	host      string
	advPort   int
	pairPort  int
	trustPort int
	at        time.Time
	degraded  bool // 未做身份校验的放行（旧版本不认 identify / 没广播配对端口）
}

// NewVerifier 构造校验器。ident 必须非空；peers 可为 nil（只做自洽校验）。
func NewVerifier(ident *Identity, peers *Peers, log *slog.Logger) *Verifier {
	if log == nil {
		log = slog.Default()
	}
	return &Verifier{
		ident: ident, peers: peers, log: log,
		ttl: 60 * time.Second, failTTL: 5 * time.Second, now: time.Now,
		ok: map[string]verifiedEntry{}, pending: map[string]bool{}, failed: map[string]time.Time{},
		failLogged: map[string]time.Time{},
	}
}

// isPaired 该 id 是否已在配对记录里（带公钥锚）。peers 为 nil 时一律否。
func (v *Verifier) isPaired(id string) bool {
	if v == nil || v.peers == nil || id == "" {
		return false
	}
	_, ok := v.peers.Get(id)
	return ok
}

// Allow 判断一条发现记录能否进设备表。首次见到或缓存过期时启动一次后台校验，
// 本次返回 false；校验通过后下一轮 mDNS 记录（或 Probe）再进来就放行。
//
// 放行的三种情形：
//  1. 校验通过（identify 的 id / 协议版本 / 公钥对上；已配对 id 还要与
//     peers.json 里记的公钥一致）；
//  2. 未配对的新设备（TOFU）不认 identify（旧版本回 unknown op）：降级为旧
//     行为放行并记 warn；
//  3. 未配对的新设备没广播配对端口（PairPort<=0，配对服务没起来）：无从校验，
//     同样按旧行为放行并标未校验，避免这类设备被整批踢出列表。
//
// 已配对的 id 不走降级：降级放行会绕过公钥锚（攻击者主动声明 pport=0 或答
// unknown op 就能冒充已配对设备顶掉发现表的地址），所以已配对 id 一律丢弃、
// 不进 ok 表；这类设备（含旧版本）的连接由 peers.json 里保存的地址兜底。
func (v *Verifier) Allow(id, addr string, port, pairPort int) bool {
	if v == nil || v.ident == nil {
		return true
	}
	if id == "" || addr == "" || id == v.ident.ID {
		return false
	}
	now := v.now()
	v.mu.Lock()
	if e, ok := v.ok[id]; ok {
		// 只有广播三元组完全一致才认这条缓存；不一致立即淘汰，重新走校验。
		if now.Sub(e.at) < v.ttl && e.host == addr && e.advPort == port && e.pairPort == pairPort {
			v.mu.Unlock()
			return true
		}
		delete(v.ok, id)
	}
	if pairPort <= 0 {
		// 已配对 id 不降级：声明 pport=0 就能绕过公钥锚去冒充已配对设备。
		// 这类设备（含旧版本）走 peers.json 里保存的地址，不进发现表。
		if v.isPaired(id) {
			v.mu.Unlock()
			v.log.Warn("发现条目已丢弃：已配对设备未广播配对端口（pport=0），无法校验身份",
				"peerID", id, "addr", addr)
			return false
		}
		// 未配对的新设备：没有配对端口，没法发起校验，按旧行为放行并标未校验。
		v.ok[id] = verifiedEntry{host: addr, advPort: port, pairPort: pairPort, trustPort: port, at: now, degraded: true}
		v.mu.Unlock()
		v.log.Debug("发现条目未广播配对端口，按旧行为放行（未校验身份）", "peerID", id, "addr", addr)
		return true
	}
	if v.pending[id] {
		v.mu.Unlock()
		return false
	}
	if t, ok := v.failed[id]; ok && now.Sub(t) < v.failTTL {
		// 冷却期内不重试、静默返回 false：不补这条限频日志的话，上层只看得到
		// 「设备一直不在表里」，看不出是校验失败在冷却（同一 id 每分钟最多一条）。
		warn := false
		if lt, seen := v.failLogged[id]; !seen || now.Sub(lt) >= failLogGap {
			v.failLogged[id] = now
			warn = true
		}
		v.mu.Unlock()
		if warn {
			v.log.Warn("发现条目身份校验失败冷却中，本轮仍不放行（稍后自动重试）",
				"peerID", id, "addr", addr, "pairPort", pairPort,
				"failedFor", now.Sub(t).Round(time.Millisecond).String(), "failTTL", v.failTTL.String())
		}
		return false
	}
	v.pending[id] = true
	v.mu.Unlock()

	go func(target, wantID, host string, advPort, pport int) {
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		res, err := Identify(ctx, target, wantID, v.ident)
		if err != nil {
			if errors.Is(err, ErrIdentifyUnsupported) {
				// 已配对 id 不降级：答 unknown op 就能绕过公钥锚冒充已配对设备。
				if v.isPaired(wantID) {
					v.mu.Lock()
					delete(v.pending, wantID)
					v.failed[wantID] = v.now()
					v.mu.Unlock()
					v.log.Warn("发现条目已丢弃：已配对设备不支持身份校验，无法核验身份（改走配对记录里的地址）",
						"peerID", wantID, "addr", target, "err", err)
					return
				}
				// 未配对的新设备是旧版本、不认 identify：不能把它永久踢出列表，降级为旧行为放行。
				v.mu.Lock()
				delete(v.pending, wantID)
				v.ok[wantID] = verifiedEntry{host: host, advPort: advPort, pairPort: pport, trustPort: advPort, at: v.now(), degraded: true}
				v.mu.Unlock()
				v.log.Warn("对方不支持身份校验（旧版本），按旧行为放行（未校验）", "peerID", wantID, "addr", target, "err", err)
				return
			}
			v.mu.Lock()
			delete(v.pending, wantID)
			v.failed[wantID] = v.now()
			v.mu.Unlock()
			if errors.Is(err, ErrIdentifyMismatch) {
				v.log.Warn("发现条目已丢弃：身份校验不符", "peerID", wantID, "addr", target, "err", err)
			} else {
				// 连不上 / 超时 / 读不到应答：默认级别下也要留一行，否则「对方
				// 一直不在设备表里」只能靠猜（冷却 failTTL 后会自动重试）。
				v.log.Info("发现条目身份校验未通过，稍后重试", "peerID", wantID,
					"addr", target, "pairPort", pport, "err", err)
			}
			return
		}
		// 已配对的 id：公钥必须与 peers.json 里记的一致（身份锚）。不比对的
		// 话，攻击者广播该 id + 自己的配对端口、用自己的证书应答就能顶掉
		// 发现表里的地址。未配对的 id 只做自洽校验，不能把自动信任堵死。
		if v.peers != nil {
			if p, ok := v.peers.Get(wantID); ok {
				want, kerr := p.Key()
				if kerr != nil || encodePub(want) != res.PubKey {
					v.mu.Lock()
					delete(v.pending, wantID)
					v.failed[wantID] = v.now()
					v.mu.Unlock()
					v.log.Warn("发现条目已丢弃：公钥与配对记录不一致（疑似冒充）",
						"peerID", wantID, "addr", target, "name", res.Name)
					return
				}
			}
		}
		// identify 返回的实际端口才是权威值；对方没报时退回广播里的。
		tp := res.TrustPort
		if tp <= 0 {
			tp = advPort
		}
		pp := res.PairPort
		if pp <= 0 {
			pp = pport
		}
		v.mu.Lock()
		delete(v.pending, wantID)
		v.ok[wantID] = verifiedEntry{host: host, advPort: advPort, pairPort: pport, trustPort: tp, at: v.now()}
		v.mu.Unlock()
		v.log.Info("身份校验通过", "peer", res.Name, "peerID", wantID, "addr", host, "trustPort", tp, "pairPort", pp)
	}(net.JoinHostPort(addr, strconv.Itoa(pairPort)), id, addr, port, pairPort)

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
	if !ok || v.now().Sub(e.at) >= v.ttl || e.host == "" || e.trustPort <= 0 {
		return "", 0, false
	}
	return e.host, e.trustPort, true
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
	resolverMu sync.RWMutex
	resolver   func(id string) (string, int, bool)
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
