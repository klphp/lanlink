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
)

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
}

// NewSyncer 构造同步器。ident/peers 可为 nil（只做本地历史时），此时注册与广播都不可用。
func NewSyncer(store *Store, ident *pair.Identity, peers *pair.Peers, log *slog.Logger) *Syncer {
	if log == nil {
		log = slog.Default()
	}
	s := &Syncer{store: store, ident: ident, peers: peers, log: log}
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

// Publish 把一条新条目推给所有已配对设备（失败只记 warn，不影响本机历史）。
func (s *Syncer) Publish(ctx context.Context, e Entry) {
	body, err := json.Marshal(pushPayload{Entry: e})
	if err != nil {
		s.log.Warn("序列化剪贴板条目失败，未广播", "id", e.ID, "err", err)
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
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if _, err := p.Call(cctx, peer, req); err != nil {
				s.log.Warn("剪贴板同步请求失败", "op", op, "peer", peer.Name, "err", err)
			}
		}(peer)
	}
}
