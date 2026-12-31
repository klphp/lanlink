// autotrust.go：局域网内自动发现即自动信任（TOFU）。
//
// 不再需要人工输 6 位配对码：同一局域网里发现到一台设备，就直接用它的配对
// 端口发起一次「trust」握手，双方各自把对方的公钥写进 peers.json。首次见面
// 只认「TLS 客户端证书里的公钥」，不看请求体里自报的公钥（证书证明它持有私钥）。
//
// 首次之后仍走原来的 TLS 双向校验（serverTLSConfig / clientTLSConfig 按
// peers.json 里的公钥核对）：同一个设备 ID 换了一把公钥 = 冒名，拒绝并留
// warn，不覆盖原记录（Peers.Trust 返回 ErrKeyChanged）。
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

// OpTrust 自动信任握手走的 op 值（复用配对端口，不消耗配对码）。
const OpTrust = "trust"

// DefaultTrustRetry 同一设备两次自动信任尝试的最小间隔。
const DefaultTrustRetry = 15 * time.Second

// maxConcurrentTrust 自动握手并发上限：100 台设备同时被发现时不至于一下开 100 个连接。
const maxConcurrentTrust = 8

// ErrKeyChanged 同一个设备 ID 报上来的公钥与已信任记录不一致（可能冒名）。
// 自动信任遇到它拒绝并留 warn，不覆盖原记录。
var ErrKeyChanged = errors.New("err.pair.keyChanged")

// AutoTrustOptions 自动信任器构造参数。
type AutoTrustOptions struct {
	// Name 本机显示名（随 trust 请求告诉对方，写进对方 peers.json）。
	Name string
	// TrustPort 本机可信通道实际监听端口。
	TrustPort int
	// PairPort 本机配对端口实际监听端口（随 trust 请求告诉对方，写进对方 peers.json）。
	PairPort int
	// Retry 同一设备两次尝试的最小间隔；<=0 用 DefaultTrustRetry。
	Retry  time.Duration
	Logger *slog.Logger
	// Now 注入时钟（测试用）；nil 用 time.Now。
	Now func() time.Time
}

// AutoTrust 在发现到新设备时自动发起 trust 握手。并发安全。
type AutoTrust struct {
	ident *Identity
	peers *Peers
	name  string
	trust int
	// pairPort 本机配对端口实际监听端口（随 trust 请求告诉对方，写进对方 peers.json）。
	pairPort int
	retry    time.Duration
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	last     map[string]time.Time
	inflight map[string]bool
	sem      chan struct{}
}

// NewAutoTrust 构造自动信任器。
func NewAutoTrust(ident *Identity, peers *Peers, opts AutoTrustOptions) *AutoTrust {
	a := &AutoTrust{
		ident: ident, peers: peers, name: opts.Name, trust: opts.TrustPort, pairPort: opts.PairPort,
		retry: opts.Retry, log: opts.Logger, now: opts.Now,
		last: map[string]time.Time{}, inflight: map[string]bool{},
		sem: make(chan struct{}, maxConcurrentTrust),
	}
	if a.retry <= 0 {
		a.retry = DefaultTrustRetry
	}
	if a.log == nil {
		a.log = slog.Default()
	}
	if a.now == nil {
		a.now = time.Now
	}
	return a
}

// Consider 看到一台发现的设备：需要的话在后台发起一次自动信任。
// 不阻塞调用方；自己（同 ID）、已信任、刚试过的都会被跳过。
func (a *AutoTrust) Consider(ctx context.Context, id, name, host string, pairPort int) {
	if a == nil || a.ident == nil || a.peers == nil {
		return
	}
	if id == "" || host == "" || id == a.ident.ID {
		return
	}
	// 已配对设备：不重走信任流程，但发现层报上来的名字与 peers.json 里存的
	// 不一致时要走一次同一条 trust 握手把名字刷新过来（能否刷新由公钥锚决定：
	// 对端 serveTrust 与本机 Trust 都校验「同一 ID 必须公钥一致」，不一致回
	// ErrKeyChanged、原记录与名字都不动）。以前这里直接 return，对方改名后
	// peers.json 还是旧名，托盘菜单显示旧名、ListDevices 显示新名，按名字
	// 反查设备的动作就点不动了。
	oldName := ""
	if a.peers.IsPaired(id) {
		p, ok := a.peers.Get(id)
		if !ok || name == "" || name == p.Name {
			return
		}
		oldName = p.Name
		if pairPort <= 0 {
			// 发现层没带配对端口时用 peers.json 里记下的；都没有就不连。
			pairPort = p.PairPort
		}
	}
	if pairPort <= 0 {
		// 没有对方的实际配对端口就不连：不拿默认常量去猜（端口现由系统分配）。
		return
	}
	now := a.now()
	a.mu.Lock()
	if a.inflight[id] {
		a.mu.Unlock()
		return
	}
	if t, ok := a.last[id]; ok && now.Sub(t) < a.retry {
		a.mu.Unlock()
		return
	}
	a.last[id] = now
	a.inflight[id] = true
	a.mu.Unlock()

	go func() {
		defer func() {
			a.mu.Lock()
			delete(a.inflight, id)
			a.mu.Unlock()
		}()
		select {
		case a.sem <- struct{}{}:
		case <-ctx.Done():
			return
		}
		defer func() { <-a.sem }()

		tctx, cancel := context.WithTimeout(ctx, 8*time.Second)
		defer cancel()
		addr := net.JoinHostPort(host, strconv.Itoa(pairPort))
		peer, added, err := a.TrustOnce(tctx, addr, id)
		if err != nil {
			if errors.Is(err, ErrKeyChanged) {
				a.log.Warn("自动信任被拒：同一设备 ID 换了公钥（可能冒名），原记录保留",
					"peer", name, "peerID", id, "err", err)
			} else if errors.Is(err, ErrPairRemote) {
				// 对方明确回绝（如操作权限为禁止）或应答不符：可读原因记一条 warn，
				// 否则本机什么都不留、看不出来为什么一直握不上。
				a.log.Warn("自动信任握手被对方回绝或应答不符",
					"peer", name, "peerID", id, "expectID", id, "addr", addr, "err", err)
			}
			return // 其余错误（对方没起配对端口等）不刷日志，等下一轮重试
		}
		if added {
			a.log.Info("已自动信任 "+peer.Name+" "+peer.ID, "peer", peer.Name, "peerID", peer.ID, "addr", peer.Addr)
			return
		}
		// 已配对设备的名称刷新：公钥锚已在 Trust / 对端 serveTrust 处校验，
		// 这里只记一句（oldName 在拨号前就已取好）。
		if oldName != "" && oldName != peer.Name {
			a.log.Info("已刷新已配对设备名称：旧名为 "+oldName+"，新名为 "+peer.Name,
				"peer", peer.Name, "oldName", oldName, "peerID", peer.ID, "addr", peer.Addr)
		}
	}()
}

// TrustOnce 同步向 addr（host:pairport）发起一次自动信任握手，成功后把对方
// 写进本机 peers.json。wantID 非空时校验响应里的 id 必须与它一致（防止
// 发现表里那条记录与真正应答的不是同一台）。
//
// 返回对方记录与「是否新写入」（false = 之前已信任，仅更新了地址）。
func (a *AutoTrust) TrustOnce(ctx context.Context, addr, wantID string) (Peer, bool, error) {
	return TrustAt(ctx, addr, a.ident, a.peers, a.name, a.trust, a.pairPort, wantID)
}

// TrustAt 向 addr（host:pairport）发起一次 trust 握手，双方各自写入 peers.json。
// 对端必须是跑着配对端口（Pairing）的 LanLink。
// localPairPort 是本机配对端口实际监听端口（>0 时随请求告诉对方，对方记进 peers.json 的 pairPort）。
func TrustAt(ctx context.Context, addr string, ident *Identity, peers *Peers, name string, localTrustPort, localPairPort int, wantID string) (Peer, bool, error) {
	cert, err := selfSignedCert(ident, time.Now())
	if err != nil {
		return Peer{}, false, fmt.Errorf("客户端生成证书失败：%w", err)
	}
	host, _, splitErr := net.SplitHostPort(addr)
	if splitErr != nil {
		return Peer{}, false, fmt.Errorf("%w: 配对地址不合法：%v", ErrPairDial, splitErr)
	}
	d := &tls.Dialer{
		NetDialer: &net.Dialer{Timeout: 12 * time.Second},
		Config: &tls.Config{
			Certificates: []tls.Certificate{cert},
			// 首次见面还没有对方的公钥：不做链校验（TOFU），下面按响应里的公钥
			// 与证书里的公钥比对；之后的连接走 clientTLSConfig 的严格校验。
			InsecureSkipVerify: true,
			MinVersion:         tls.VersionTLS13,
		},
	}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return Peer{}, false, fmt.Errorf("%w: %v", ErrPairDial, err)
	}
	defer conn.Close()
	tc := conn.(*tls.Conn)
	_ = tc.SetDeadline(time.Now().Add(10 * time.Second))
	if err := tc.Handshake(); err != nil {
		return Peer{}, false, fmt.Errorf("%w: 握手失败：%v", ErrPairDial, err)
	}

	st := tc.ConnectionState()
	if len(st.PeerCertificates) == 0 {
		return Peer{}, false, fmt.Errorf("%w: 对端没有出示证书", ErrPairRemote)
	}
	pub, ok := st.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
	if !ok {
		return Peer{}, false, fmt.Errorf("%w: 对端证书公钥类型不支持", ErrPairRemote)
	}

	req := pairingRequest{Op: OpTrust, ID: ident.ID, Name: name, TrustPort: localTrustPort, PairPort: localPairPort}
	b, err := json.Marshal(req)
	if err != nil {
		return Peer{}, false, err
	}
	if _, err := tc.Write(append(b, '\n')); err != nil {
		return Peer{}, false, fmt.Errorf("%w: 发送请求失败：%v", ErrPairDial, err)
	}
	var resp pairingResponse
	dec := json.NewDecoder(io.LimitReader(tc, 64<<10))
	if err := dec.Decode(&resp); err != nil {
		return Peer{}, false, fmt.Errorf("%w: 读响应失败：%v", ErrPairRemote, err)
	}
	if !resp.OK {
		if resp.Code == ErrPairPermissionDenied.Error() {
			return Peer{}, false, ErrPairPermissionDenied
		}
		return Peer{}, false, fmt.Errorf("%w: %s", ErrPairRemote, resp.Error)
	}
	if resp.PubKey != "" && resp.PubKey != base64.StdEncoding.EncodeToString(pub) {
		return Peer{}, false, fmt.Errorf("%w: 响应公钥与证书不一致", ErrPairRemote)
	}
	if resp.ID == "" || resp.Name == "" {
		return Peer{}, false, fmt.Errorf("%w: 响应缺 id 或 name", ErrPairRemote)
	}
	if resp.ID == ident.ID {
		return Peer{}, false, fmt.Errorf("%w: 对端回了自己的 id", ErrPairRemote)
	}
	if wantID != "" && resp.ID != wantID {
		return Peer{}, false, fmt.Errorf("%w: 应答设备 id 与发现记录不一致", ErrPairRemote)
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
	added, err := peers.Trust(peer)
	if err != nil {
		return Peer{}, false, err
	}
	if got, ok := peers.Get(peer.ID); ok {
		return got, added, nil
	}
	return peer, added, nil
}

// serveTrust 服务端处理一条 trust 请求：把对方（公钥以 TLS 客户端证书为准）
// 写进本机 peers.json。同一 ID 换了公钥 → 拒绝并留 warn，不覆盖原记录。
func (p *Pairing) serveTrust(tc *tls.Conn, raw net.Conn, pub ed25519.PublicKey, req pairingRequest) {
	// 本机「操作权限 = 禁止」是总闸：连自动信任握手也不许改本机 peers.json。
	if p.opPerm != nil && p.opPerm() == "deny" {
		p.logger.Warn("自动信任被拒：本机操作权限为禁止",
			"peer", req.Name, "peerID", req.ID, "op", OpTrust)
		p.writeResp(tc, pairingResponse{Code: ErrPairPermissionDenied.Error(), Error: ErrPairPermissionDenied.Error()})
		return
	}
	if req.ID == "" || req.Name == "" {
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "missing id or name"})
		return
	}
	if req.ID == p.ident.ID {
		p.writeResp(tc, pairingResponse{Code: ErrBadCode.Error(), Error: "self"})
		return
	}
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
		PairPort: req.PairPort,
	}
	added, err := p.peers.Trust(peer)
	if err != nil {
		if errors.Is(err, ErrKeyChanged) {
			p.logger.Warn("自动信任被拒：同一设备 ID 换了公钥（可能冒名），原记录保留",
				"peer", req.Name, "peerID", req.ID, "err", err)
		} else {
			p.logger.Warn("自动信任写入 peers.json 失败", "peer", req.Name, "peerID", req.ID, "err", err)
		}
		p.writeResp(tc, pairingResponse{Code: ErrPairRemote.Error(), Error: err.Error()})
		return
	}
	if added {
		p.logger.Info("已自动信任 "+req.Name+" "+req.ID, "peer", req.Name, "peerID", req.ID)
	}
	p.writeResp(tc, pairingResponse{
		OK:        true,
		ID:        p.ident.ID,
		Name:      p.name,
		PubKey:    base64.StdEncoding.EncodeToString(p.ident.PublicKey),
		TrustPort: p.trust,
		PairPort:  p.Port(),
	})
}
