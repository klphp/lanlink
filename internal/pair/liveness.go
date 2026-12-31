package pair

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"strconv"
	"sync"
	"time"
)

// liveness.go：已配对设备的主动存活探测（不依赖 mDNS 的兜底）。
//
// 背景：mDNS 在部分网络/系统上收不到组播应答（Windows 实测：发现表里永远
// 只有自己），已配对设备只能以 offline 出现在设备表里。这里定时用
// peers.json 里记的地址向对端的配对端口发一次 identity 查询（只读，不改
// 任何一侧的 peers.json），身份校验通过（id 相符 + 公钥与配对记录一致）
// 后记一条带 TTL 的「可信直连可达」记录：TTL 内视为在线，过期自动失效。

const (
	// DefaultLivenessTTL 一条探测结果的有效期（过期即变回离线）。
	DefaultLivenessTTL = 60 * time.Second
	// DefaultLivenessInterval 两轮探测的间隔。
	DefaultLivenessInterval = 15 * time.Second
	// livenessProbeTimeout 单台设备一次探测的超时。
	livenessProbeTimeout = 5 * time.Second
)

// liveEntry 一台设备最近一次探测通过的时间与学到的配对端口。
// 两个字段语义独立：at 只看「最近一次成功」的时刻（Alive 的 TTL 判据），
// 探测失败只清 at、保留 pairPort，这样对端临时不在线后还能用学到的端口重试。
type liveEntry struct {
	at       time.Time
	pairPort int // 上次探测成功学到的配对端口（失败不丢，下轮复用）
}

// identifyFunc 向某地址发一次身份查询（默认 Identify；测试可注入计数桩）。
type identifyFunc func(ctx context.Context, addr, wantID string, ident *Identity) (IdentifyResult, error)

// LivenessOptions 构造选项。
type LivenessOptions struct {
	// Log 日志（nil 用 slog.Default）。
	Log *slog.Logger
	// TTL 探测结果有效期（<=0 用 DefaultLivenessTTL）。
	TTL time.Duration
	// Interval Run 的探测间隔（<=0 用 DefaultLivenessInterval）。
	Interval time.Duration
	// Now 时钟（测试可注入；nil 用 time.Now）。
	Now func() time.Time
	// PairPortOf 取某台设备当前的配对端口（0 = 不知道，不再退回默认端口）。
	PairPortOf func(id string) int
	// OpPerm 本机操作权限取值；返回 "deny" 时整轮不探测、也不改任何状态。
	OpPerm func() string
	// SkipProbe 返回 true 表示这台不用探（例如发现层已经判它在线）；nil 不跳过。
	SkipProbe func(id string) bool
}

// Liveness 已配对设备的主动存活表（带 TTL）。
type Liveness struct {
	ident      *Identity
	peers      *Peers
	log        *slog.Logger
	ttl        time.Duration
	interval   time.Duration
	now        func() time.Time
	pairPortOf func(id string) int
	opPerm     func() string
	skipProbe  func(id string) bool
	identify   identifyFunc

	mu    sync.Mutex
	alive map[string]liveEntry
	busy  map[string]bool
}

// NewLiveness 构造存活探测表。ident / peers 可为 nil（对应能力不可用，方法为空操作）。
func NewLiveness(ident *Identity, peers *Peers, opts LivenessOptions) *Liveness {
	l := &Liveness{
		ident:      ident,
		peers:      peers,
		log:        opts.Log,
		ttl:        opts.TTL,
		interval:   opts.Interval,
		now:        opts.Now,
		pairPortOf: opts.PairPortOf,
		opPerm:     opts.OpPerm,
		skipProbe:  opts.SkipProbe,
		identify:   Identify,
		alive:      map[string]liveEntry{},
		busy:       map[string]bool{},
	}
	if l.log == nil {
		l.log = slog.Default()
	}
	if l.ttl <= 0 {
		l.ttl = DefaultLivenessTTL
	}
	if l.interval <= 0 {
		l.interval = DefaultLivenessInterval
	}
	if l.now == nil {
		l.now = time.Now
	}
	return l
}

// Alive 某台设备是否在 TTL 内探测通过（即「可信直连可达」）。
func (l *Liveness) Alive(id string) bool {
	if l == nil || id == "" {
		return false
	}
	if l.ident != nil && id == l.ident.ID {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.alive[id]
	if !ok {
		return false
	}
	// TTL 一过即失效：这里不删记录（下次探测还会用它的 pairPort），只判过期。
	return l.now().Sub(e.at) < l.ttl
}

// Run 周期探测（阻塞，直到 ctx 结束）；启动后先探一轮，不等第一个 tick。
func (l *Liveness) Run(ctx context.Context) {
	if l == nil {
		return
	}
	l.Probe(ctx)
	t := time.NewTicker(l.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			l.Probe(ctx)
		}
	}
}

// Probe 跑一轮探测：对 peers.json 里每条尚未在 TTL 内可达的记录发一次 identity
// 查询。本机操作权限为「禁止」时直接返回（不探测、不改任何状态）。
func (l *Liveness) Probe(ctx context.Context) {
	if l == nil || l.ident == nil || l.peers == nil {
		return
	}
	if l.opPerm != nil && l.opPerm() == "deny" {
		return
	}
	for _, p := range l.peers.List() {
		if ctx.Err() != nil {
			return
		}
		if p.ID == "" || p.ID == l.ident.ID {
			continue
		}
		if l.Alive(p.ID) {
			continue
		}
		if l.skipProbe != nil && l.skipProbe(p.ID) {
			continue
		}
		l.probeOne(ctx, p)
	}
}

// probeOne 对一台已配对设备做一次探测：按 target() 给出的候选端口依次尝试，
// 第一个通过公钥锚校验的应答即算可达并记下学到的配对端口。
func (l *Liveness) probeOne(ctx context.Context, p Peer) {
	host, ports, ok := l.target(p)
	if !ok || len(ports) == 0 {
		return
	}
	wasAlive := l.Alive(p.ID)
	l.mu.Lock()
	if l.busy[p.ID] {
		l.mu.Unlock()
		return
	}
	l.busy[p.ID] = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		delete(l.busy, p.ID)
		l.mu.Unlock()
	}()

	var lastPort int
	var lastErr error
	for _, port := range ports {
		if ctx.Err() != nil {
			return
		}
		target := net.JoinHostPort(host, strconv.Itoa(port))
		pctx, cancel := context.WithTimeout(ctx, livenessProbeTimeout)
		res, err := l.identify(pctx, target, p.ID, l.ident)
		cancel()
		if err != nil {
			// 候选端口不对（没在听 / 不认 identify）：换下一个候选，不算结论。
			lastPort, lastErr = port, err
			continue
		}
		// 已配对设备走公钥锚：应答里的公钥必须与 peers.json 里记的一致，
		// 否则视为冒名，不算可达（口径与 Verifier 一致）。
		want, kerr := p.Key()
		if kerr != nil || encodePub(want) != res.PubKey {
			lastPort, lastErr = port, errors.New("公钥与配对记录不一致（疑似冒充）")
			continue
		}
		pp := res.PairPort
		if pp <= 0 {
			pp = port
		}
		l.mu.Lock()
		l.alive[p.ID] = liveEntry{at: l.now(), pairPort: pp}
		l.mu.Unlock()
		l.log.Info("已配对设备探测通过", "peer", p.Name, "peerID", p.ID,
			"addr", host, "pairPort", pp, "ttl", l.ttl.String())
		return
	}
	if lastErr != nil {
		l.drop(p.ID, wasAlive, host, lastPort, lastErr)
	}
}

// drop 探测失败：只清「最近成功时间」（Alive 因此变 false），保留学到的
// pairPort 供下轮用同一端口重试；原本可达时留一行 warn。
func (l *Liveness) drop(id string, wasAlive bool, host string, port int, err error) {
	l.mu.Lock()
	if e, ok := l.alive[id]; ok {
		e.at = time.Time{}
		l.alive[id] = e
	}
	l.mu.Unlock()
	if wasAlive {
		l.log.Warn("已配对设备探测失败，标为离线", "peerID", id, "addr", host, "pairPort", port, "err", err)
		return
	}
	l.log.Debug("已配对设备探测未通", "peerID", id, "addr", host, "pairPort", port, "err", err)
}

// target 算出探测目标的候选地址（host + 配对端口，按优先级去重，最多 2 个）。
// 主机取 ResolveTrustAddr 的口径（发现层优先、其次 peers.json 的地址）。
//
// 配对端口先认三处已知来源，依次：
//  1. 发现层给的实际配对端口；
//  2. peers.json 该条记录存下的配对端口（配对/自动信任时对端告诉我们的）；
//  3. 上次探测成功学到的配对端口。
//
// 三处都没有（旧 peers.json 没记 pairPort，且 mDNS 收不到应答的现场）时，
// 不再直接放弃，改为给两个候选端口各试一次：① peers.json 记录 addr 的端口
// （可信通道端口），② DefaultPairingPort。候选只是「猜一次」，不产生任何
// 安全结论：每个候选都要过公钥锚校验，通过了才记在线并把应答里的 pairPort
// 当作学到的真实端口；下一轮起就走上面第 3 处，不再试候选。
func (l *Liveness) target(p Peer) (host string, ports []int, ok bool) {
	raw := ResolveTrustAddr(p)
	if raw == "" {
		return "", nil, false
	}
	h, rawPort, err := net.SplitHostPort(raw)
	if err != nil || h == "" {
		return "", nil, false
	}
	if l.pairPortOf != nil {
		if pp := l.pairPortOf(p.ID); pp > 0 {
			return h, []int{pp}, true
		}
	}
	if p.PairPort > 0 {
		return h, []int{p.PairPort}, true
	}
	l.mu.Lock()
	last := l.alive[p.ID].pairPort
	l.mu.Unlock()
	if last > 0 {
		return h, []int{last}, true
	}
	var out []int
	seen := map[int]bool{}
	add := func(port int) {
		if port <= 0 || seen[port] {
			return
		}
		seen[port] = true
		out = append(out, port)
	}
	if n, err := strconv.Atoi(rawPort); err == nil {
		add(n)
	}
	add(DefaultPairingPort)
	if len(out) == 0 {
		return "", nil, false
	}
	return h, out, true
}
