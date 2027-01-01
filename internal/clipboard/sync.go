package clipboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/chanio"
	"github.com/klphp/lanlink/internal/pair"
)

// 通道操作名（走 internal/pair 的可信通道，一行 JSON 请求 / 一行响应）。
const (
	OpPush   = "clip.push"
	OpDelete = "clip.delete"
	OpLock   = "clip.lock"
	// OpDigest 只回条目 hash 列表（不带内容），用于重连后按 hash 对账补缺。
	OpDigest = "clip.digest"
)

// 推送重试与环境对账的参数。
const (
	// pushAttempts 一条推送最多尝试几次（首次 + 2 次重试）。
	pushAttempts = 3
	// pushBackoff 重试基础间隔，第 n 次重试等 pushBackoff*n。
	pushBackoff = 2 * time.Second
	// callTimeout 单条通道请求超时。
	callTimeout = 15 * time.Second
)

// 对账推送的预算与退避（变量，测试可调）。
var (
	// reconcilePushBudget 单台设备每轮对账最多推的原始内容字节数；超出的条目留到下一轮，
	// 避免一次对账把几十 MB 内容全序列化一遍把 CPU / 内存打满。
	reconcilePushBudget = 8 << 20
	// maxPushEntryBytes 单条超过这个大小就不再对账重推（只 warn 一次）：一条大图
	// 重推一次要占满 15s 超时并对端照样可能超时，反复重试只是在烧 CPU。
	maxPushEntryBytes = 4 << 20
	// reconcileBackoffMax 对账失败退避上限。
	reconcileBackoffMax = 5 * time.Minute
)

// marshalPushPayload 序列化一条推送载荷（变量，测试可注入计数以断言「没重复序列化」）。
var marshalPushPayload = func(e Entry) ([]byte, error) {
	return json.Marshal(pushPayload{Entry: e})
}

// reconcileInterval 定期按 hash 对账的间隔（变量，测试可缩短）；某台设备推送
// 失败后标记 dirty，下一个周期就对这台设备补一遍缺的条目（去重由对端 hash
// 保证幂等）。启动时也会把所有已配对设备标 dirty 跑一遍，补齐离线期间漏的。
var reconcileInterval = 15 * time.Second

// Pusher 统一用 chanio.Pusher（同形状，收敛为一份）。
type Pusher = chanio.Pusher

// pairPusher 默认实现：用本机身份经 TLS 通道调 pair.Call。
type pairPusher struct {
	ident *pair.Identity
	addr  func(pair.Peer) string
}

func (p pairPusher) Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error) {
	return pair.Call(ctx, p.addr(peer), p.ident, peer, req)
}

// pushPayload 新增条目的载荷。
type pushPayload struct {
	Entry Entry `json:"entry"`
}

// idPayload 删除 / 锁定变化的载荷。
type idPayload struct {
	ID     string `json:"id"`
	Locked bool   `json:"locked,omitempty"`
}

// Syncer 在已配对设备之间同步剪贴板历史。
//
// 口径：
//   - 新增条目、锁定状态变化会推给所有已配对设备；
//   - 删除请求只在本机生效，远端发来的删除一律忽略并记一条 warn；
//   - 本机「操作权限 = 禁止」时拒收远端同步请求（错误键 err.clipboard.permissionDenied），
//     并记一条 warn；不静默丢弃。
type Syncer struct {
	store *Store
	ident *pair.Identity
	peers *pair.Peers
	self  string
	log   *slog.Logger

	mu   sync.Mutex
	push Pusher
	// dirty 推送失败的设备 id：下一个 reconcile 周期会对它整表按 hash 补缺。
	dirty map[string]bool
	// reconcile 失败按设备退避：next 之前不重试，step 每次失败翻倍（上限 reconcileBackoffMax）。
	backoff     map[string]time.Time
	backoffStep map[string]time.Duration
	// warnedOversize 超限条目只 warn 一次（key = 条目 hash）。
	warnedOversize map[string]bool
	// now 时钟（测试注入）。
	now func() time.Time
}

// digestPayload 对账请求 / 响应：只带 hash 列表。
type digestPayload struct {
	Hashes []string `json:"hashes"`
}

// NewSyncer 构造同步器。ident/peers 可为 nil（只做本地历史时），此时注册与广播都不可用。
func NewSyncer(store *Store, ident *pair.Identity, peers *pair.Peers, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.Default()
	}
	s := &Syncer{store: store, ident: ident, peers: peers, log: log, dirty: map[string]bool{},
		backoff: map[string]time.Time{}, backoffStep: map[string]time.Duration{},
		warnedOversize: map[string]bool{}, now: time.Now}
	if ident != nil {
		s.self = ident.ID
	}
	if ident != nil && peers != nil {
		s.push = pairPusher{ident: ident, addr: func(p pair.Peer) string { return p.Addr }}
	}
	return s
}

// SetPusher 注入自定义 Pusher（测试用）。
func (s *Syncer) SetPusher(p Pusher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.push = p
}

func (s *Syncer) pusher() Pusher {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.push
}

// Register 把同步用的三个操作挂到配对通道服务端上。
func (s *Syncer) Register(srv *pair.Server) {
	if srv == nil {
		return
	}
	srv.Handle(OpPush, s.handlePush)
	srv.Handle(OpDelete, s.handleDelete)
	srv.Handle(OpLock, s.handleLock)
	srv.Handle(OpDigest, s.handleDigest)
}

// handleDigest 回本机条目的 hash 列表；请求带 hashes 时表示「你有这些，我缺的回我」，
// 但这里只回自己的全量，由调用方做差集（口径简单、幂等）。
func (s *Syncer) handleDigest(ctx context.Context, body json.RawMessage) (any, error) {
	if err := s.allowInbound(OpDigest, ""); err != nil {
		return nil, err
	}
	hashes := s.store.hashList()
	return digestPayload{Hashes: hashes}, nil
}

// allowInbound 本机操作权限是否允许远端同步请求；不允许时记 warn 并返回错误。
func (s *Syncer) allowInbound(op string, from string) error {
	if s.store.opPerm() == "deny" {
		s.log.Warn("本机操作权限为禁止，拒收远端剪贴板同步请求", "op", op, "from", from)
		return ErrDenied
	}
	return nil
}

func (s *Syncer) handlePush(ctx context.Context, body json.RawMessage) (any, error) {
	if err := s.allowInbound(OpPush, ""); err != nil {
		return nil, err
	}
	var p pushPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadPayload, err)
	}
	e := p.Entry
	if e.ID == "" || (e.Kind != KindText && e.Kind != KindImage) {
		return nil, fmt.Errorf("%w：条目缺少 id 或 kind 不合法", ErrBadPayload)
	}
	if e.Hash == "" {
		if e.Kind == KindText {
			e.Hash = HashContent([]byte(e.Text))
		} else {
			e.Hash = HashContent(e.Data)
		}
	}
	if e.Size == 0 {
		if e.Kind == KindText {
			e.Size = len(e.Text)
		} else {
			e.Size = len(e.Data)
		}
	}
	if e.CreatedAt.IsZero() {
		e.CreatedAt = time.Now().UTC()
	}
	got, added, err := s.store.addEntry(e)
	if err != nil {
		return nil, err
	}
	if added {
		s.log.Info("收到远端剪贴板条目", "id", got.ID, "kind", got.Kind)
	}
	return map[string]any{"id": got.ID, "added": added}, nil
}

// handleDelete 远端发来的删除请求：忽略（删除只有本机可做）。
func (s *Syncer) handleDelete(ctx context.Context, body json.RawMessage) (any, error) {
	var p idPayload
	_ = json.Unmarshal(body, &p)
	s.log.Warn("收到远端删除剪贴板条目的请求，已忽略（删除只有本机可做）", "id", p.ID)
	return nil, ErrRemoteDeleteIgnored
}

// handleLock 远端发来的锁定状态变化：同步到本机历史。
func (s *Syncer) handleLock(ctx context.Context, body json.RawMessage) (any, error) {
	if err := s.allowInbound(OpLock, ""); err != nil {
		return nil, err
	}
	var p idPayload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadPayload, err)
	}
	if p.ID == "" {
		return nil, fmt.Errorf("%w：缺少 id", ErrBadPayload)
	}
	if err := s.store.SetLocked(p.ID, p.Locked); err != nil {
		if errors.Is(err, ErrNotFound) {
			s.log.Warn("远端同步的锁定状态对应条目在本机不存在", "id", p.ID)
		}
		return nil, err
	}
	return map[string]any{"id": p.ID, "locked": p.Locked}, nil
}

// ErrBadPayload 通道请求载荷不合法。
var ErrBadPayload = errors.New("err.clipboard.badPayload")

// broadcast 把一条请求推给所有已配对设备。失败会重试；仍失败的设备记进
// dirty，由 Run 的定期对账按 hash 补齐它缺的条目。
func (s *Syncer) broadcast(ctx context.Context, op string, body json.RawMessage) {
	if s.peers == nil {
		return
	}
	p := s.pusher()
	if p == nil {
		return
	}
	for _, peer := range s.peers.List() {
		req := pair.Request{Op: op, Body: body}
		go func(peer pair.Peer) {
			if err := s.callWithRetry(ctx, p, peer, req); err != nil {
				s.log.Warn("剪贴板同步请求失败（已重试，稍后按 hash 对账补齐）", "op", op, "peer", peer.Name, "err", err)
				s.markDirty(peer.ID)
			}
		}(peer)
	}
}

// callWithRetry 发一条通道请求，失败按 pushBackoff*n 退避重试到 pushAttempts 次。
func (s *Syncer) callWithRetry(ctx context.Context, p Pusher, peer pair.Peer, req pair.Request) error {
	var lastErr error
	for attempt := 0; attempt < pushAttempts; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(pushBackoff * time.Duration(attempt)):
			}
		}
		cctx, cancel := context.WithTimeout(ctx, callTimeout)
		resp, err := p.Call(cctx, peer, req)
		cancel()
		if err == nil && resp.OK {
			return nil
		}
		if err == nil {
			err = errors.New(resp.Error)
		}
		lastErr = err
	}
	return lastErr
}

func (s *Syncer) markDirty(peerID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.dirty == nil {
		s.dirty = map[string]bool{}
	}
	if peerID != "" {
		s.dirty[peerID] = true
	}
}

// Run 定期按 hash 对账：启动先给所有已配对设备标 dirty（补齐离线期间本机新增
// 的条目），之后每 reconcileInterval 对 dirty 设备比对 hash 列表、只补缺的。
// 对端按 hash 去重，重复推同一 hash 是幂等的。阻塞直到 ctx 取消。
func (s *Syncer) Run(ctx context.Context) {
	if s.store == nil || s.peers == nil || s.pusher() == nil {
		return
	}
	s.mu.Lock()
	for _, p := range s.peers.List() {
		s.dirty[p.ID] = true
	}
	s.mu.Unlock()
	t := time.NewTicker(reconcileInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.reconcile(ctx)
		}
	}
}

// reconcile 对所有标记 dirty 的设备补一遍缺的条目。
func (s *Syncer) reconcile(ctx context.Context) {
	p := s.pusher()
	if p == nil {
		return
	}
	s.mu.Lock()
	dirty := make([]string, 0, len(s.dirty))
	for id := range s.dirty {
		dirty = append(dirty, id)
	}
	s.dirty = map[string]bool{}
	s.mu.Unlock()
	if len(dirty) == 0 {
		return
	}
	want := map[string]bool{}
	for _, id := range dirty {
		want[id] = true
	}
	for _, peer := range s.peers.List() {
		if !want[peer.ID] {
			continue
		}
		s.reconcilePeer(ctx, p, peer)
	}
}

// reconcilePeer 对一台设备做一次按 hash 补缺。
//
// 开销约束（现场 clipboard.json 26MB、99 条）：
//   - 只读条目的 hash / 大小元信息（Store.meta），不做全表深拷贝；
//   - 缺的条目先按大小筛一遍：超过 maxPushEntryBytes 的跳过并只 warn 一次；
//   - 每轮最多推 reconcilePushBudget 字节，剩下的留到下一轮（dirty 保持）；
//   - 这一轮有失败就按设备退避（15s → 30s → … 上限 reconcileBackoffMax），不再每 15s 撞。
func (s *Syncer) reconcilePeer(ctx context.Context, p Pusher, peer pair.Peer) {
	if wait, ok := s.backoffWait(peer.ID); ok {
		s.log.Debug("对账在退避期内，跳过", "peer", peer.Name, "wait", wait.Round(time.Second))
		s.markDirty(peer.ID)
		return
	}
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	resp, err := p.Call(cctx, peer, pair.Request{Op: OpDigest})
	cancel()
	if err != nil || !resp.OK {
		s.log.Warn("对端 hash 列表取不到，稍后再试", "peer", peer.Name, "err", err)
		s.noteFailure(peer.ID)
		s.markDirty(peer.ID)
		return
	}
	var d digestPayload
	if err := json.Unmarshal(resp.Body, &d); err != nil {
		s.log.Warn("对端 hash 列表解析失败", "peer", peer.Name, "err", err)
		s.noteFailure(peer.ID)
		s.markDirty(peer.ID)
		return
	}
	have := make(map[string]bool, len(d.Hashes))
	for _, h := range d.Hashes {
		have[h] = true
	}
	metas := s.store.meta() // 从旧到新，只含 hash / 大小
	sent, failed, skipped, deferred := 0, 0, 0, 0
	var budget int64 = int64(reconcilePushBudget)
	for _, m := range metas {
		if have[m.Hash] {
			continue
		}
		if m.Size > maxPushEntryBytes {
			skipped++
			s.warnOversize(peer, m)
			continue
		}
		if int64(m.Size) > budget {
			// 预算用完：余下的留到下一轮（dirty 保留），不要一轮里全序列化一遍。
			deferred++
			continue
		}
		e, ok := s.store.Get(m.ID)
		if !ok {
			continue
		}
		body, merr := marshalPushPayload(e)
		if merr != nil {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, callTimeout)
		resp, cerr := p.Call(cctx, peer, pair.Request{Op: OpPush, Body: body})
		cancel()
		if cerr != nil || !resp.OK {
			failed++
			continue
		}
		budget -= int64(m.Size)
		sent++
	}
	switch {
	case failed > 0:
		s.noteFailure(peer.ID)
	case sent > 0:
		s.noteSuccess(peer.ID)
	}
	if failed > 0 || deferred > 0 {
		s.markDirty(peer.ID)
	}
	if sent > 0 || failed > 0 || deferred > 0 {
		s.log.Info("剪贴板按 hash 对账补齐", "peer", peer.Name, "sent", sent,
			"failed", failed, "skippedOversize", skipped, "deferred", deferred,
			"theyHave", len(d.Hashes))
	}
}

// backoffWait 设备是否还在退避期。
func (s *Syncer) backoffWait(peerID string) (time.Duration, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	until, ok := s.backoff[peerID]
	if !ok {
		return 0, false
	}
	now := s.now()
	if !now.Before(until) {
		return 0, false
	}
	return until.Sub(now), true
}

// noteFailure 记一次失败并把该设备的退避时间拉长（15s → 30s → … 上限）。
func (s *Syncer) noteFailure(peerID string) {
	if peerID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.backoff == nil {
		s.backoff = map[string]time.Time{}
	}
	if s.backoffStep == nil {
		s.backoffStep = map[string]time.Duration{}
	}
	step := s.backoffStep[peerID]
	if step <= 0 {
		step = reconcileInterval
	} else {
		step *= 2
		if step > reconcileBackoffMax {
			step = reconcileBackoffMax
		}
	}
	s.backoffStep[peerID] = step
	s.backoff[peerID] = s.now().Add(step)
}

// noteSuccess 对账成功后清掉该设备的退避。
func (s *Syncer) noteSuccess(peerID string) {
	if peerID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.backoff, peerID)
	delete(s.backoffStep, peerID)
}

// warnOversize 单条超过 maxPushEntryBytes 时只 warn 一次（按 hash 记），
// 否则每 15s 的对账都会重复刷同一条。
func (s *Syncer) warnOversize(peer pair.Peer, m entryMeta) {
	s.mu.Lock()
	if s.warnedOversize == nil {
		s.warnedOversize = map[string]bool{}
	}
	seen := s.warnedOversize[m.Hash]
	s.warnedOversize[m.Hash] = true
	s.mu.Unlock()
	if seen {
		return
	}
	s.log.Warn("剪贴板条目超过对账推送上限，已跳过（不再每轮重推；需要时人工清掉这条）",
		"peer", peer.Name, "id", m.ID, "size", m.Size, "limit", maxPushEntryBytes)
}

// Publish 把一条新条目推给所有已配对设备（失败重试后仍失败则记 warn 并排队对账，
// 不影响本机历史）。
func (s *Syncer) Publish(ctx context.Context, e Entry) {
	body, err := marshalPushPayload(e)
	if err != nil {
		s.log.Warn("序列化剪贴板条目失败，未广播", "id", e.ID, "err", err)
		return
	}
	if len(body)+256 > pair.MaxLineBytes {
		s.log.Warn("剪贴板条目超过通道上限，未广播（不截断，避免对端解出 invalid json）",
			"id", e.ID, "size", e.Size, "body", len(body), "limit", pair.MaxLineBytes)
		return
	}
	s.broadcast(ctx, OpPush, body)
}

// PublishLock 把锁定状态变化推给所有已配对设备。
func (s *Syncer) PublishLock(ctx context.Context, id string, locked bool) {
	body, _ := json.Marshal(idPayload{ID: id, Locked: locked})
	s.broadcast(ctx, OpLock, body)
}

// PublishDelete 把删除请求推给所有已配对设备（对方按规则会忽略，仅作通知）。
func (s *Syncer) PublishDelete(ctx context.Context, id string) {
	body, _ := json.Marshal(idPayload{ID: id})
	s.broadcast(ctx, OpDelete, body)
}
