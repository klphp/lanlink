package transfer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/chanio"
	"github.com/klphp/lanlink/internal/pair"
)

// Pusher 发一条通道请求的最小接口；默认实现走 pair.Call，测试可注入假实现。
// 与 internal/clipboard 的 Pusher 同一套形状。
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

// Sender 发送端：把本地文件经可信通道推给已配对设备。
//
// 一次传输 = offer → 若干 chunk → finish（失败发 abort）。每条请求都带同一个
// 传输 id，接收方按 id 维护会话；发送端本地也记一份 Transfer 供界面画进度。
type Sender struct {
	ident *pair.Identity
	peers *pair.Peers
	log   *slog.Logger
	now   func() time.Time
	idGen func() string
	chunk int // 每块字节数，测试可改小
	// perCallTimeout 单条通道请求超时（pair 内部 ioTimeout=10s）。
	perCallTimeout time.Duration

	mu        sync.Mutex
	push      Pusher
	transfers map[string]*Transfer
	order     []string
}

// SenderOptions 构造参数。
type SenderOptions struct {
	Logger *slog.Logger
	// Chunk 每块原始字节数，0 = ChunkSize。
	Chunk int
	// Pusher 测试可注入；nil 时用 pair.Call（需要 ident/peers）。
	Pusher Pusher
	// Addr 配对记录的地址解析（默认取 peer.Addr）。
	Addr func(pair.Peer) string
	// Timeout 单条请求超时，0 = 10s。
	Timeout time.Duration
}

// NewSender 构造发送端。ident/peers 可为 nil（此时只做本地进度记录；
// 真正发送需要注入 Pusher）。
func NewSender(ident *pair.Identity, peers *pair.Peers, opts SenderOptions) *Sender {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	chunk := opts.Chunk
	if chunk <= 0 {
		chunk = ChunkSize
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	s := &Sender{
		ident:          ident,
		peers:          peers,
		log:            log,
		now:            time.Now,
		idGen:          newUUID,
		chunk:          chunk,
		perCallTimeout: timeout,
		push:           opts.Pusher,
		transfers:      map[string]*Transfer{},
	}
	if s.push == nil && ident != nil {
		addr := opts.Addr
		if addr == nil {
			addr = func(p pair.Peer) string { return p.Addr }
		}
		s.push = pairPusher{ident: ident, addr: addr}
	}
	return s
}

// SetPusher 注入自定义 Pusher（测试用）。
func (s *Sender) SetPusher(p Pusher) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.push = p
}

func (s *Sender) pusher() Pusher {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.push
}

// SendFile 把本地文件 src 推给 peer。返回这次传输的 id（即使中途失败也返回，
// 便于界面查错误）与错误。整个流程同步执行，调用方可用 goroutine 并行。
//
// 失败时发送 abort 让接收方删掉临时文件；返回的 error 是明确的拒绝原因
// （如操作权限为禁止时的 "err.transfer.permissionDenied: ..."）。
func (s *Sender) SendFile(ctx context.Context, peer pair.Peer, src string) (string, error) {
	id := s.idGen()
	id, err := s.send(ctx, id, peer, src)
	return id, err
}

func (s *Sender) send(ctx context.Context, id string, peer pair.Peer, src string) (string, error) {
	f, err := os.Open(src)
	if err != nil {
		s.record(&Transfer{
			ID: id, Name: filepath.Base(src), Status: StatusFailed,
			Error: fmt.Sprintf("打开文件失败：%v", err), StartedAt: s.now(),
			PeerID: peer.ID, PeerName: peer.Name,
		})
		return id, fmt.Errorf("打开文件失败：%w", err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		s.record(&Transfer{
			ID: id, Name: filepath.Base(src), Status: StatusFailed,
			Error: fmt.Sprintf("读取文件信息失败：%v", err), StartedAt: s.now(),
			PeerID: peer.ID, PeerName: peer.Name,
		})
		return id, fmt.Errorf("读取文件信息失败：%w", err)
	}
	if st.IsDir() {
		err := fmt.Errorf("%w：不支持文件夹打包，只发单个文件", ErrBadPayload)
		s.record(&Transfer{
			ID: id, Name: filepath.Base(src), Status: StatusFailed,
			Error: err.Error(), StartedAt: s.now(), PeerID: peer.ID, PeerName: peer.Name,
		})
		return id, err
	}
	size := st.Size()
	if size > maxFileBytes {
		err := fmt.Errorf("%w：文件 %d 字节超过上限 %d", ErrTooLarge, size, int64(maxFileBytes))
		s.record(&Transfer{
			ID: id, Name: filepath.Base(src), Status: StatusFailed,
			Error: err.Error(), StartedAt: s.now(), PeerID: peer.ID, PeerName: peer.Name,
		})
		return id, err
	}

	name := filepath.Base(src)
	t := &Transfer{
		ID: id, Name: name, Size: size, Bytes: 0, Status: StatusInProgress,
		PeerID: peer.ID, PeerName: peer.Name, StartedAt: s.now(),
	}
	s.record(t)

	// 1) offer：先报文件名与大小。
	if _, err := s.call(ctx, peer, payload{Phase: PhaseOffer, ID: id, Name: name, Size: size}); err != nil {
		s.fail(id, err)
		return id, err
	}

	// 2) chunk：按块发内容；任何一块失败都发 abort 并记失败原因。
	var sent int64
	var callErr error
	_, cerr := chanio.Send(f, s.chunk, func(seq int, data []byte) error {
		if _, err := s.call(ctx, peer, payload{
			Phase: PhaseChunk, ID: id, Seq: seq,
			Data: chanio.EncodeChunk(data),
		}); err != nil {
			callErr = err
			return err
		}
		sent += int64(len(data))
		s.progress(id, sent)
		return nil
	}, func() { s.abort(ctx, peer, id) })
	if cerr != nil {
		// 任何一块失败都发过 abort（Send 的 abort 回调），这里记失败原因。
		err := cerr
		if callErr == nil {
			// 不是 s.call 失败 → 读本地文件失败。
			err = fmt.Errorf("读本地文件失败：%w", cerr)
		}
		s.fail(id, err)
		return id, err
	}

	// 3) finish：接收方 fsync + rename 后回最终落盘名（同名时会改名）。
	var rp reply
	if err := s.callReply(ctx, peer, payload{Phase: PhaseFinish, ID: id}, &rp); err != nil {
		s.fail(id, err)
		return id, err
	}
	now := s.now()
	s.finish(id, StatusDone, "", rp.Name, now)
	s.log.Info("文件已发送", "id", id, "to", peer.Name, "name", rp.Name, "bytes", sent)
	return id, nil
}

// abort 通知接收方放弃（失败原因已经在发送端记下了）。
func (s *Sender) abort(ctx context.Context, peer pair.Peer, id string) {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if _, err := s.call(cctx, peer, payload{Phase: PhaseAbort, ID: id}); err != nil {
		s.log.Warn("发送 abort 失败（接收方会按超时清理临时文件）", "id", id, "err", err)
	}
}

// call 发一条 file.send 请求，返回响应里的 body。
func (s *Sender) call(ctx context.Context, peer pair.Peer, p payload) (reply, error) {
	var out reply
	err := s.callReply(ctx, peer, p, &out)
	return out, err
}

func (s *Sender) callReply(ctx context.Context, peer pair.Peer, p payload, out *reply) error {
	pu := s.pusher()
	if pu == nil {
		return errors.New("没有可用的通道（未配对身份或未注入 Pusher）")
	}
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("序列化请求失败：%w", err)
	}
	cctx, cancel := context.WithTimeout(ctx, s.perCallTimeout)
	defer cancel()
	resp, err := pu.Call(cctx, peer, pair.Request{Op: OpSend, Body: body})
	if err != nil {
		// 对端明确拒绝时 err 里带原因（含错误码），原样带走。
		return err
	}
	if len(resp.Body) > 0 && out != nil {
		if jerr := json.Unmarshal(resp.Body, out); jerr != nil {
			return fmt.Errorf("响应 body 不是合法 JSON：%w", jerr)
		}
	}
	return nil
}

// record 记一条传输状态（新 id 追加），保留到达顺序。
func (s *Sender) record(t *Transfer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.transfers[t.ID]; !ok {
		s.order = append(s.order, t.ID)
	}
	cp := *t
	s.transfers[t.ID] = &cp
}

func (s *Sender) progress(id string, bytes int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.transfers[id]; ok {
		t.Bytes = bytes
	}
}

func (s *Sender) fail(id string, err error) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.transfers[id]; ok {
		t.Status = StatusFailed
		t.Error = err.Error()
		t.FinishedAt = &now
	}
}

func (s *Sender) finish(id, status, cause, name string, at time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t, ok := s.transfers[id]; ok {
		t.Status = status
		t.Error = cause
		if name != "" {
			t.Name = name
		}
		t.FinishedAt = &at
	}
}

// List 所有发送记录（按开始顺序）。
func (s *Sender) List() []Transfer {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Transfer, 0, len(s.order))
	for _, id := range s.order {
		if t, ok := s.transfers[id]; ok {
			out = append(out, *t)
		}
	}
	return out
}

// Get 按 id 取一条发送记录。
func (s *Sender) Get(id string) (Transfer, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.transfers[id]
	if !ok {
		return Transfer{}, false
	}
	return *t, true
}
