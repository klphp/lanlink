package clipboard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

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

// reconcileInterval 定期按 hash 对账的间隔（变量，测试可缩短）；某台设备推送
// 失败后标记 dirty，下一个周期就对这台设备补一遍缺的条目（去重由对端 hash
// 保证幂等）。启动时也会把所有已配对设备标 dirty 跑一遍，补齐离线期间漏的。
var reconcileInterval = 15 * time.Second

// Pusher 发一条通道请求的最小接口；默认实现走 pair.Call，测试可注入假实现。
type Pusher interface {
	Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error)
}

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
	s := &Syncer{store: store, ident: ident, peers: peers, log: log, dirty: map[string]bool{}}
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
	entries := s.store.List()
	hashes := make([]string, 0, len(entries))
	for _, e := range entries {
		hashes = append(hashes, e.Hash)
	}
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

func (s *Syncer) reconcilePeer(ctx context.Context, p Pusher, peer pair.Peer) {
	cctx, cancel := context.WithTimeout(ctx, callTimeout)
	resp, err := p.Call(cctx, peer, pair.Request{Op: OpDigest})
	cancel()
	if err != nil || !resp.OK {
		s.log.Warn("对端 hash 列表取不到，稍后再试", "peer", peer.Name, "err", err)
		s.markDirty(peer.ID)
		return
	}
	var d digestPayload
	if err := json.Unmarshal(resp.Body, &d); err != nil {
		s.log.Warn("对端 hash 列表解析失败", "peer", peer.Name, "err", err)
		return
	}
	have := map[string]bool{}
	for _, h := range d.Hashes {
		have[h] = true
	}
	// 从旧到新推（List 是最新在前），让对端淘汰顺序与本机一致。
	entries := s.store.List()
	sent, failed := 0, 0
	for i := len(entries) - 1; i >= 0; i-- {
		e := entries[i]
		if have[e.Hash] {
			continue
		}
		body, merr := json.Marshal(pushPayload{Entry: e})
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
		sent++
	}
	if failed > 0 {
		s.markDirty(peer.ID)
	}
	if sent > 0 || failed > 0 {
		s.log.Info("剪贴板按 hash 对账补齐", "peer", peer.Name, "sent", sent, "failed", failed, "theyHave", len(d.Hashes))
	}
}

// Publish 把一条新条目推给所有已配对设备（失败重试后仍失败则记 warn 并排队对账，
// 不影响本机历史）。
func (s *Syncer) Publish(ctx context.Context, e Entry) {
	body, err := json.Marshal(pushPayload{Entry: e})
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
