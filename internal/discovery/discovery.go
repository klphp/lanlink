// Package discovery 局域网设备发现（mDNS / DNS-SD）。
//
// 只做一件事：让同一局域网里的设备互相看见。没有配对、没有通道、没有
// 文件传输，也没有任何「主机 / 主从 / 选举」概念 —— 每台设备对等，
// 这里只回答「现在网里有谁」。
//
// 结构分三层：
//  1. Transport：把 mDNS 收发抽成接口，单测注入假实现，不绑网口；
//  2. registry（peers.go）：设备表，同一 ID 合并成一条、超时标离线不删；
//  3. Discovery：周期查询 + 订阅回调，对外只暴露 List / Get / Subscribe。
package discovery

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/hashicorp/mdns"
)

// ServiceName 本机在 mDNS 上注册的服务类型（加上 local. 即完整域名）。
const ServiceName = "_lanlink._tcp"

// ProtocolVersion 写进 TXT 的 ver，后面协议不兼容时靠它区分。
const ProtocolVersion = "1"

// Defaults：查询周期、单次查询超时、判离线阈值。
const (
	DefaultInterval = 5 * time.Second
	DefaultTimeout  = 1 * time.Second
	DefaultOffAfter = 10 * time.Second
)

// Advertisement 本机对外广播的内容。
type Advertisement struct {
	ID      string // 设备唯一 ID
	Name    string // 设备显示名
	Version string // 协议版本，空则用 ProtocolVersion
	Port    int    // 服务端口（可信通道实际监听端口）；0 表示端口还没定，不广播
	// PairPort 配对端口（配对码服务实际监听端口）；0 表示不广播（对端退回默认端口）
	PairPort int
	Instance string // 服务实例名，空则由 Name+ID 生成
}

// TXT 返回要写进 mDNS TXT 记录的键值。
func (a Advertisement) TXT() []string {
	ver := a.Version
	if ver == "" {
		ver = ProtocolVersion
	}
	txt := BuildTXT(a.ID, a.Name, ver)
	if a.PairPort > 0 {
		txt = append(txt, "pport="+strconv.Itoa(a.PairPort))
	}
	return txt
}

// Transport 抽象 mDNS 的收发。真实实现是 mdnsTransport，单测用假实现。
type Transport interface {
	// Query 对 service 做一次 PTR 查询，把每条结果交给 emit；
	// ctx 取消或查询超时后返回。
	Query(ctx context.Context, service string, emit func(record))
	// Advertise 注册本机服务，返回停止函数。
	Advertise(adv Advertisement) (stop func(), err error)
}

// Options Discovery 的构造参数，零值即默认值。
type Options struct {
	Service  string
	Interval time.Duration
	Timeout  time.Duration
	// OffAfter 多久没再听到就标离线（记录保留）。
	OffAfter time.Duration
	// OwnID 自己的设备 ID：自己广播回来的条目不算「对方设备」。
	OwnID  string
	Logger *slog.Logger
	// Now 注入时钟，单测用；默认 time.Now。
	Now func() time.Time
	// Verify 身份校验闸门：广播只当线索，进设备表前必须过它。返回 false 则
	// 本条丢弃（不入表、不通知）。nil 表示不校验（单测/旧行为）。
	Verify func(id, addr string, port, pairPort int) bool
}

// Discovery 是发现服务的主体。
type Discovery struct {
	tr       Transport
	svc      string
	interval time.Duration
	timeout  time.Duration
	ownID    string
	log      *slog.Logger
	now      func() time.Time
	verify   func(id, addr string, port, pairPort int) bool
	reg      *registry

	subMu  sync.Mutex
	subs   map[int]func([]Peer)
	nextID int

	probeMu   sync.Mutex
	lastProbe time.Time
	probeGap  time.Duration
}

// New 构造发现服务。必须传 Transport（真实场景传 MDNSTransport()）。
func New(tr Transport, opts Options) *Discovery {
	d := &Discovery{
		tr:       tr,
		svc:      opts.Service,
		interval: opts.Interval,
		timeout:  opts.Timeout,
		ownID:    opts.OwnID,
		log:      opts.Logger,
		now:      opts.Now,
		verify:   opts.Verify,
		subs:     map[int]func([]Peer){},
	}
	if d.svc == "" {
		d.svc = ServiceName
	}
	if d.interval <= 0 {
		d.interval = DefaultInterval
	}
	if d.timeout <= 0 {
		d.timeout = DefaultTimeout
	}
	if d.log == nil {
		d.log = slog.Default()
	}
	if d.now == nil {
		d.now = time.Now
	}
	offAfter := opts.OffAfter
	if offAfter <= 0 {
		offAfter = DefaultOffAfter
	}
	d.reg = newRegistry(offAfter)
	d.probeGap = 2 * time.Second
	return d
}

// List 列出全部见过的设备（含离线的，按名称排序）。
func (d *Discovery) List() []Peer {
	return d.reg.list(d.now())
}

// Get 按设备 ID 取一台。
func (d *Discovery) Get(id string) (Peer, bool) {
	return d.reg.get(id, d.now())
}

// Subscribe 订阅设备表变化。回调在锁外执行，拿到的是设备表拷贝；
// 返回的 cancel 用于退订（可重复调用）。
func (d *Discovery) Subscribe(fn func([]Peer)) (cancel func()) {
	d.subMu.Lock()
	id := d.nextID
	d.nextID++
	d.subs[id] = fn
	d.subMu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			d.subMu.Lock()
			delete(d.subs, id)
			d.subMu.Unlock()
		})
	}
}

// notify 把最新设备表推给订阅者。先在锁内取拷贝，再在锁外逐个调回调 ——
// 回调里再调 List()/Subscribe() 不会死锁。
func (d *Discovery) notify() {
	peers := d.reg.list(d.now())

	d.subMu.Lock()
	subs := make([]func([]Peer), 0, len(d.subs))
	for _, fn := range d.subs {
		subs = append(subs, fn)
	}
	d.subMu.Unlock()

	for _, fn := range subs {
		fn(peers)
	}
}

// Observe 处理一条从网络上收到的原始记录：校验 TXT → 去重入表 → 通知。
// 缺字段或取值不对的条目丢弃并打 warn（点明是哪条、缺什么），不入表。
func (d *Discovery) Observe(rec record) {
	a, err := parseTXT(rec.TXT)
	if err != nil {
		d.log.Warn("发现条目已丢弃：TXT 不完整",
			"instance", rec.Instance, "addr", rec.Addr, "err", err)
		return
	}
	if d.ownID != "" && a.ID == d.ownID {
		return // 自己广播回来的
	}
	a.Addr = rec.Addr
	a.Port = rec.Port
	if d.verify != nil && !d.verify(a.ID, a.Addr, a.Port, a.PairPort) {
		return // 身份未通过校验：广播只是线索，不入设备表
	}
	if d.reg.observe(a, d.now()) {
		d.notify()
	}
}

// Sweep 把超时没再听到的设备标离线（不删记录），有变化就通知。
func (d *Discovery) Sweep() {
	if d.reg.sweep(d.now()) {
		d.notify()
	}
}

// Advertise 注册本机服务，返回停止函数（可重复调用）：广播自己的
// id/name/ver 与真实监听端口。端口为 0 时明确报错，不广播假端口。
func (d *Discovery) Advertise(adv Advertisement) (stop func(), err error) {
	return d.tr.Advertise(adv)
}

// Probe 立刻发起一轮查询（阻塞到本轮结束），供「打开设备页/配对页」即时刷新用。
// 节流：距上一次 Probe 不足 minGap 时直接返回，避免每次渲染都发一轮组播。
func (d *Discovery) Probe(ctx context.Context) {
	now := d.now()
	d.probeMu.Lock()
	if !d.lastProbe.IsZero() && now.Sub(d.lastProbe) < d.probeGap {
		d.probeMu.Unlock()
		return
	}
	d.lastProbe = now
	d.probeMu.Unlock()
	d.QueryOnce(ctx)
}

// QueryOnce 做一轮查询（阻塞到超时或 ctx 结束），然后扫一次离线。
func (d *Discovery) QueryOnce(ctx context.Context) {
	qctx, cancel := context.WithTimeout(ctx, d.timeout)
	defer cancel()
	d.tr.Query(qctx, d.svc, d.Observe)
	d.Sweep()
}

// Run 周期查询直到 ctx 结束。先立刻查一轮，之后每 Interval 一轮；
// 另外每轮之前扫一次离线，保证沉默的设备在 OffAfter 后被标 offline。
func (d *Discovery) Run(ctx context.Context) {
	d.QueryOnce(ctx)
	t := time.NewTicker(d.interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.QueryOnce(ctx)
		}
	}
}

// ── 设备 ID ────────────────────────────────────────────────

// deviceIDFile 设备 ID 落盘文件名。刻意不写进 settings.json：
// 设置是用户可编辑的 8 个字段，设备身份是内部标识，混在一起容易被改坏。
const deviceIDFile = "device-id"

// LoadOrCreateDeviceID 读取本机设备 ID；文件不存在就生成 UUID 写盘。
//
// 只写一次（0600），之后永远读同一个值 —— 设备 ID 变了，对方设备眼里
// 就是另一台机器。内容被改坏时报错而不是重新生成，避免悄悄换身份。
func LoadOrCreateDeviceID(dir string) (string, error) {
	if strings.TrimSpace(dir) == "" {
		base, err := os.UserConfigDir()
		if err != nil {
			return "", fmt.Errorf("拿不到用户配置目录：%w", err)
		}
		dir = filepath.Join(base, "lanlink")
	}
	path := filepath.Join(dir, deviceIDFile)

	raw, err := os.ReadFile(path)
	switch {
	case err == nil:
		id := strings.TrimSpace(string(raw))
		if !validID(id) {
			return "", fmt.Errorf("设备 ID 文件内容不合法（%s）：应为 UUID 形式，请删除该文件后重启", path)
		}
		return id, nil
	case errors.Is(err, os.ErrNotExist):
		// 首次启动：生成并写入
	default:
		return "", fmt.Errorf("读取设备 ID 失败：%w", err)
	}

	id, err := newUUID()
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("创建设备 ID 目录失败：%w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		// 并发启动时另一个进程先建了：读它的即可
		if errors.Is(err, os.ErrExist) {
			if raw, err2 := os.ReadFile(path); err2 == nil {
				if got := strings.TrimSpace(string(raw)); validID(got) {
					return got, nil
				}
			}
		}
		return "", fmt.Errorf("写入设备 ID 失败：%w", err)
	}
	if _, err := f.WriteString(id + "\n"); err != nil {
		f.Close()
		return "", fmt.Errorf("写入设备 ID 失败：%w", err)
	}
	if err := f.Close(); err != nil {
		return "", fmt.Errorf("写入设备 ID 失败：%w", err)
	}
	return id, nil
}

// validID 设备 ID 只接受 UUID 形式（36 位，8-4-4-4-12 的十六进制）。
func validID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, c := range s {
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
				return false
			}
		}
	}
	return true
}

// newUUID 生成 v4 UUID（16 字节随机，设版本与变体位）。
func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("生成设备 ID 失败：%w", err)
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:32], nil
}

// ── 真实 mDNS 实现 ─────────────────────────────────────────

// logAdapter 把 go 标准库 log 的行转进 slog，mdns 内部的告警不丢。
// 「Failed to listen to both unicast and multicast on IPv6」是无 IPv6 组播的
// 机器每轮查询都会刷的一条噪声（只关 IPv6 查询后它仍会出现一次），压到 debug。
type logAdapter struct{ log *slog.Logger }

func (l logAdapter) Write(p []byte) (int, error) {
	if msg := strings.TrimSpace(string(p)); msg != "" {
		lvl := slog.LevelWarn
		if strings.Contains(msg, "Failed to listen to both unicast and multicast on IPv6") {
			lvl = slog.LevelDebug
		}
		l.log.Log(context.Background(), lvl, "mdns", "msg", msg)
	}
	return len(p), nil
}

// mdnsTransport 基于 github.com/hashicorp/mdns 的 Transport 实现。
type mdnsTransport struct {
	log *slog.Logger
	// 限频日志（每 queryWarnGap 每 key 最多一条）：每 5 秒一轮查询，
	// 持续失败/持续收不到包时不能每轮都刷。
	warnMu   sync.Mutex
	warnLast map[string]time.Time
	now      func() time.Time
}

// queryWarnGap 查询告警的最小间隔。
const queryWarnGap = time.Minute

// warnLimited 按 key 限频打一行 warn：同一 key 每 queryWarnGap 最多一条。
func (t *mdnsTransport) warnLimited(key, msg string, args ...any) {
	nowFn := t.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	t.warnMu.Lock()
	if t.warnLast == nil {
		t.warnLast = map[string]time.Time{}
	}
	if last, seen := t.warnLast[key]; seen && now.Sub(last) < queryWarnGap {
		t.warnMu.Unlock()
		return
	}
	t.warnLast[key] = now
	t.warnMu.Unlock()
	t.log.Warn(msg, args...)
}

// warnQuery 查询出错时打一行限频 warn（点名错在哪，便于下一轮真机定责）。
func (t *mdnsTransport) warnQuery(err error) {
	t.warnLimited("query", "mDNS 查询失败（本轮没收到任何应答就可能因此看不到设备）", "err", err)
}

// MDNSTransport 返回走真实网络的 Transport。
func MDNSTransport(logger *slog.Logger) Transport {
	if logger == nil {
		logger = slog.Default()
	}
	return &mdnsTransport{log: logger}
}

func (t *mdnsTransport) goLogger() *log.Logger {
	return log.New(logAdapter{log: t.log}, "", 0)
}

// Query 做一次 PTR 查询。结果边收边 emit，查询结束后返回。
func (t *mdnsTransport) Query(ctx context.Context, service string, emit func(record)) {
	params := mdns.DefaultParams(service)
	params.Logger = t.goLogger()
	// 只跑 IPv4：本机（以及不少家用/办公网络）没有可用的 IPv6 组播地址，
	// 开着会在每轮查询都刷一行 bind udp6 失败告警，噪音盖过真问题。
	// IPv6 地址仍然能通过 TCP 连接用上（只关查询端）。
	params.DisableIPv6 = true
	entries := make(chan *mdns.ServiceEntry, 64)
	params.Entries = entries

	done := make(chan struct{})
	var got atomic.Int64
	go func() {
		defer close(done)
		for e := range entries {
			if e == nil {
				continue
			}
			got.Add(1)
			emit(toRecord(e))
		}
	}()

	// QueryContext 在超时或 ctx 取消后返回；返回后不会再往 entries 发，
	// 这时 close 才安全。出错（建不出收发端点 / ctx 取消）不吞：限频打一行
	// warn，否则「一台设备都发现不到」时看不到任何线索。
	if err := mdns.QueryContext(ctx, params); err != nil && !errors.Is(err, context.DeadlineExceeded) && !errors.Is(err, context.Canceled) {
		t.warnQuery(err)
	}
	close(entries)
	<-done
	// 一轮查询一条应答都没收到时留一行限频 warn：这正是「Windows 侧看不到
	// Mac / 设备表里那台一直 offline」的可观察信号（区分「没收到广播」与
	// 「收到但校验没过」）。
	if got.Load() == 0 {
		t.warnLimited("empty", "mDNS 本轮查询没有收到任何应答（对方广播没到，或本机收不到组播）",
			"service", service)
	}
}

// Advertise 注册本机服务。端口为 0（尚未监听）时明确报错，不广播假端口。
func (t *mdnsTransport) Advertise(adv Advertisement) (stop func(), err error) {
	if adv.Port <= 0 {
		return nil, errors.New("服务端口未定（0），本轮不对外广播")
	}
	if adv.ID == "" || adv.Name == "" {
		return nil, errors.New("广播缺少 id 或 name")
	}
	instance := adv.Instance
	if instance == "" {
		// 实例名带 ID 前 8 位：同名设备在同一网段也互不覆盖
		instance = adv.Name + " " + shortID(adv.ID)
	}
	svc, err := mdns.NewMDNSService(instance, ServiceName, "", "", adv.Port, nil, adv.TXT())
	if err != nil {
		return nil, fmt.Errorf("构造 mDNS 服务失败：%w", err)
	}
	srv, err := mdns.NewServer(&mdns.Config{Zone: svc, Logger: t.goLogger()})
	if err != nil {
		return nil, fmt.Errorf("启动 mDNS 广播失败：%w", err)
	}
	var once sync.Once
	return func() { once.Do(func() { _ = srv.Shutdown() }) }, nil
}

// shortID 取设备 ID 前 8 位（去掉连字符），用于区分同名设备。
func shortID(id string) string {
	s := strings.ReplaceAll(id, "-", "")
	if len(s) > 8 {
		s = s[:8]
	}
	return s
}

// toRecord 把 mdns 的条目转成本包的记录单元。
func toRecord(e *mdns.ServiceEntry) record {
	addr := ""
	if e.AddrV4 != nil {
		addr = e.AddrV4.String()
	} else if e.AddrV6 != nil {
		addr = e.AddrV6.String()
	}
	return record{Instance: e.Name, Addr: addr, Port: e.Port, TXT: e.InfoFields}
}

// 编译期保证 logAdapter 满足 log 的输出要求。
var _ io.Writer = logAdapter{}
