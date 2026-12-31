package transfer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// 临时文件前缀/后缀：receiveDir 里的半成品长这样，一眼能认出是未完成的传输。
const (
	tempPrefix = ".lanlink-"
	tempSuffix = ".part"
	dirPerm    = 0o700
	filePerm   = 0o600
)

// sessionIdleTimeout 一个没走完的 offer 最多留这么久，超时清掉临时文件。
const sessionIdleTimeout = 10 * time.Minute

// Receiver 接收端的「发送文件」处理：把对端推来的文件原子写入本地目录。
//
// 所有文件系统操作都在 r.mu 内完成（单写者）：同一时刻只有一个会话在写盘，
// 同名改名判定不会撞车。每个阶段的通道请求由 pair.Server 的连接 goroutine
// 调进来，因此 Handle 必须自己加锁。
type Receiver struct {
	dirFn   func() string
	opPerm  func() string
	log     *slog.Logger
	now     func() time.Time
	idGen   func() string
	syncFs  func(*os.File) error // 落盘钩子：测试注入失败以验证「中途失败删临时文件」
	renameF func(oldpath, newpath string) error

	mu        sync.Mutex
	sessions  map[string]*session
	transfers map[string]*Transfer
	order     []string
}

// session 一次进行中的接收。
type session struct {
	id       string
	name     string
	size     int64
	tmp      string
	file     *os.File
	received int64
	nextSeq  int
	peer     string
	started  time.Time
	lastSeen time.Time
}

// ReceiverOptions 构造参数（都可空）。
type ReceiverOptions struct {
	// Dir 接收目录（绝对路径）。取 settings 的 receiveDir 展开后的值。
	// 为空时按「~/Downloads/LanLink」展开。
	Dir func() string
	// OpPerm 本机操作权限读取函数，返回 "allow" / "deny"。nil = 允许。
	OpPerm func() string
	Logger *slog.Logger
}

// NewReceiver 构造接收端。
func NewReceiver(opts ReceiverOptions) *Receiver {
	r := &Receiver{
		dirFn:     opts.Dir,
		opPerm:    opts.OpPerm,
		log:       opts.Logger,
		now:       time.Now,
		idGen:     newUUID,
		syncFs:    func(f *os.File) error { return f.Sync() },
		renameF:   os.Rename,
		sessions:  map[string]*session{},
		transfers: map[string]*Transfer{},
	}
	if r.dirFn == nil {
		r.dirFn = func() string {
			p, err := ExpandHome("~/Downloads/LanLink")
			if err != nil {
				return ""
			}
			return p
		}
	}
	if r.opPerm == nil {
		r.opPerm = func() string { return "allow" }
	}
	if r.log == nil {
		r.log = slog.Default()
	}
	return r
}

// SetLogger 设置日志器。
func (r *Receiver) SetLogger(l *slog.Logger) {
	if l == nil {
		l = slog.Default()
	}
	r.mu.Lock()
	r.log = l
	r.mu.Unlock()
}

// Register 把 file.send 操作挂到配对通道服务端上。
func (r *Receiver) Register(srv *pair.Server) {
	if srv == nil {
		return
	}
	srv.Handle(OpSend, r.Handle)
}

// allowInbound 本机操作权限是否允许远端发送文件；不允许时记 warn 并返回
// 带原因的错误（ErrDenied），让对端拿到明确的拒绝理由而不是静默超时。
func (r *Receiver) allowInbound(op, from string) error {
	if r.opPerm() == "deny" {
		r.log.Warn("本机操作权限为禁止，拒收远端文件传输请求", "op", op, "from", from, "err", ErrDenied.Error())
		return ErrDenied
	}
	return nil
}

// Handle 是一条 file.send 请求的处理函数（pair.HandlerFunc 签名）。
func (r *Receiver) Handle(ctx context.Context, body json.RawMessage) (any, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadPayload, err)
	}
	if err := r.allowInbound(p.Phase, ""); err != nil {
		return nil, err
	}
	switch p.Phase {
	case PhaseOffer:
		return r.onOffer(p)
	case PhaseChunk:
		return r.onChunk(p)
	case PhaseFinish:
		return r.onFinish(p)
	case PhaseAbort:
		return r.onAbort(p)
	default:
		return nil, fmt.Errorf("%w：未知 phase %q", ErrBadPayload, p.Phase)
	}
}

// onOffer 收下 offer：清洗文件名、校验大小、建接收目录、开临时文件。
func (r *Receiver) onOffer(p payload) (any, error) {
	name, err := cleanName(p.Name)
	if err != nil {
		return nil, err
	}
	if p.Size < 0 {
		return nil, fmt.Errorf("%w：大小不能是负数", ErrBadPayload)
	}
	if p.Size > maxFileBytes {
		return nil, fmt.Errorf("%w：文件 %d 字节超过上限 %d", ErrTooLarge, p.Size, int64(maxFileBytes))
	}
	if p.ID == "" {
		p.ID = r.idGen()
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	r.sweepLocked()

	dir := r.dirFn()
	if dir == "" {
		return nil, errors.New("接收目录未配置")
	}
	if err := os.MkdirAll(dir, dirPerm); err != nil {
		return nil, fmt.Errorf("创建接收目录失败：%w", err)
	}
	if old, ok := r.sessions[p.ID]; ok {
		// 同一个 id 再 offer 一次：旧会话作废，临时文件删掉。
		old.closeAndRemove()
		delete(r.sessions, p.ID)
	}
	f, err := os.CreateTemp(dir, tempPrefix+"*"+tempSuffix)
	if err != nil {
		return nil, fmt.Errorf("创建临时文件失败：%w", err)
	}
	if err := f.Chmod(filePerm); err != nil {
		_ = f.Close()
		removeQuiet(f.Name())
		return nil, fmt.Errorf("设置临时文件权限失败：%w", err)
	}
	now := r.now()
	r.sessions[p.ID] = &session{
		id: p.ID, name: name, size: p.Size, tmp: f.Name(), file: f,
		peer: p.Name, started: now, lastSeen: now,
	}
	r.putTransferLocked(&Transfer{
		ID: p.ID, Name: name, Size: p.Size, Bytes: 0,
		Status: StatusInProgress, PeerID: p.ID, StartedAt: now,
	})
	r.log.Info("接收文件：收到传输请求", "id", p.ID, "name", name, "size", p.Size)
	return reply{ID: p.ID, Phase: PhaseOffer, Name: name}, nil
}

// onChunk 收一段内容，写进临时文件。
func (r *Receiver) onChunk(p payload) (any, error) {
	data, err := base64.StdEncoding.DecodeString(p.Data)
	if err != nil {
		return nil, fmt.Errorf("%w：data 不是合法 base64", ErrBadPayload)
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.sessions[p.ID]
	if !ok {
		return nil, fmt.Errorf("%w：id %s", ErrNoSession, p.ID)
	}
	if p.Seq != s.nextSeq {
		return nil, fmt.Errorf("%w：块序号不对（收到 %d，应为 %d）", ErrBadPayload, p.Seq, s.nextSeq)
	}
	if s.received+int64(len(data)) > s.size {
		return nil, fmt.Errorf("%w：写入后超过声明的文件大小 %d", ErrBadPayload, s.size)
	}
	if _, err := s.file.Write(data); err != nil {
		r.failSessionLocked(s, fmt.Errorf("写临时文件失败：%w", err))
		return nil, fmt.Errorf("写临时文件失败：%w", err)
	}
	s.received += int64(len(data))
	s.nextSeq++
	s.lastSeen = r.now()
	if t, ok := r.transfers[p.ID]; ok {
		t.Bytes = s.received
	}
	return reply{ID: p.ID, Phase: PhaseChunk, Bytes: s.received}, nil
}

// onFinish 收齐：校验大小 → fsync → 选不冲突的落盘名 → rename → 目录 fsync。
// 任何一步失败都删掉临时文件，不留下半个文件。
func (r *Receiver) onFinish(p payload) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	s, ok := r.sessions[p.ID]
	if !ok {
		return nil, fmt.Errorf("%w：id %s", ErrNoSession, p.ID)
	}
	if s.received != s.size {
		err := fmt.Errorf("%w：声明 %d 字节，只收到 %d 字节", ErrBadPayload, s.size, s.received)
		r.failSessionLocked(s, err)
		return nil, err
	}
	if err := r.syncFs(s.file); err != nil {
		err = fmt.Errorf("临时文件落盘失败：%w", err)
		r.failSessionLocked(s, err)
		return nil, err
	}
	if err := s.file.Close(); err != nil {
		s.file = nil
		err = fmt.Errorf("关闭临时文件失败：%w", err)
		r.failSessionLocked(s, err)
		return nil, err
	}
	s.file = nil

	dir := filepath.Dir(s.tmp)
	// 内容去重：接收目录里已有同内容文件（同名或 name (k).ext）就删掉临时
	// 文件、不落盘，直接把已有文件名回给发送方（duplicate=true）。
	if hash, herr := fileSHA256(s.tmp); herr == nil {
		if existing, ok := findDuplicate(dir, s.name, s.size, hash); ok {
			removeQuiet(s.tmp)
			delete(r.sessions, p.ID)
			now := r.now()
			if t, ok := r.transfers[p.ID]; ok {
				t.Status = StatusDone
				t.Name = existing
				t.Bytes = s.received
				t.FinishedAt = &now
			}
			r.log.Info("接收文件：内容重复，已跳过", "id", p.ID, "name", existing, "size", s.size)
			return reply{ID: p.ID, Phase: PhaseFinish, Name: existing, Bytes: s.received, Duplicate: true}, nil
		}
	}
	final := uniquePath(dir, s.name)
	if err := r.renameF(s.tmp, final); err != nil {
		err = fmt.Errorf("落盘改名失败：%w", err)
		r.failSessionLocked(s, err)
		return nil, err
	}
	syncDir(dir)
	delete(r.sessions, p.ID)

	finalName := filepath.Base(final)
	now := r.now()
	if t, ok := r.transfers[p.ID]; ok {
		t.Status = StatusDone
		t.Name = finalName
		t.Bytes = s.received
		t.FinishedAt = &now
	}
	r.log.Info("接收文件：已完成", "id", p.ID, "name", finalName, "bytes", s.received)
	return reply{ID: p.ID, Phase: PhaseFinish, Name: finalName, Bytes: s.received}, nil
}

// onAbort 发送方放弃：删临时文件，记为失败并带原因。
func (r *Receiver) onAbort(p payload) (any, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.sessions[p.ID]
	if !ok {
		return reply{ID: p.ID, Phase: PhaseAbort}, nil
	}
	r.failSessionLocked(s, errors.New("发送方中止传输"))
	delete(r.sessions, p.ID)
	return reply{ID: p.ID, Phase: PhaseAbort, Bytes: s.received}, nil
}

// failSessionLocked 记一次失败并清理会话（临时文件删掉）。调用方须持锁。
func (r *Receiver) failSessionLocked(s *session, cause error) {
	s.closeAndRemove()
	delete(r.sessions, s.id)
	now := r.now()
	if t, ok := r.transfers[s.id]; ok {
		if t.Status != StatusDone {
			t.Status = StatusFailed
			t.Error = cause.Error()
			t.FinishedAt = &now
		}
	}
	r.log.Warn("接收文件失败", "id", s.id, "name", s.name, "err", cause)
}

// sweepLocked 清掉长时间没有进展的会话（对端掉线等），删掉它们的临时文件。
func (r *Receiver) sweepLocked() {
	cutoff := r.now().Add(-sessionIdleTimeout)
	for id, s := range r.sessions {
		if s.lastSeen.Before(cutoff) {
			r.failSessionLocked(s, errors.New("会话超时（对端没有继续传）"))
			delete(r.sessions, id)
		}
	}
}

// closeAndRemove 关掉会话的文件句柄并删掉临时文件。
func (s *session) closeAndRemove() {
	if s.file != nil {
		_ = s.file.Close()
		s.file = nil
	}
	if s.tmp != "" {
		removeQuiet(s.tmp)
	}
}

// putTransferLocked 记录/更新一条传输状态，保留到达顺序。调用方须持锁。
func (r *Receiver) putTransferLocked(t *Transfer) {
	if _, ok := r.transfers[t.ID]; !ok {
		r.order = append(r.order, t.ID)
	}
	cp := *t
	r.transfers[t.ID] = &cp
}

// List 返回所有传输记录（按开始顺序）。
func (r *Receiver) List() []Transfer {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]Transfer, 0, len(r.order))
	for _, id := range r.order {
		if t, ok := r.transfers[id]; ok {
			out = append(out, *t)
		}
	}
	return out
}

// Get 按 id 取一条传输记录。
func (r *Receiver) Get(id string) (Transfer, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	t, ok := r.transfers[id]
	if !ok {
		return Transfer{}, false
	}
	return *t, true
}

// ActiveSessions 当前进行中的会话数（调试/测试观察用）。
func (r *Receiver) ActiveSessions() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.sessions)
}
