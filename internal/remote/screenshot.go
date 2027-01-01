// Package remote 通过 internal/pair 的可信通道做「跨机截屏」。
//
// 两个操作（与 file.send 一样走 pair.Server.Handle 注册 + pair.Call 调用）：
//
//	screen.displays  取对方设备的显示器列表（id / 宽高 / 主屏）
//	screen.capture   截取对方屏幕，按 phase 分块传回图片字节：
//	                 begin（对方截屏、建立会话）→ chunk … → end（收尾）
//
// 约定：
//   - 被截方不弹确认框：完全按本机「操作权限」开关自动应答。禁止时回
//     err.screenshot.permissionDenied，文案写明「对方设备（<名称>）的操作权限为禁止」；
//   - 被截方没有屏幕录制授权 / 截到全黑帧：把 internal/screenshot 的明确错误
//     （含指引文案）原样带回，发起方原样展示，不当成功；
//   - 截屏期间被截方的托盘图标由 OnCaptureState(true) 切到「正在被截屏」，
//     结束（成功 / 失败 / abort）后 OnCaptureState(false) 恢复；
//   - 图片落在发起方（本机）的 screenshotDir，文件名 Screen-YYYYMMDD-HHMMSS.<ext>，
//     原子写（同目录临时文件 → fsync → rename），同名加序号；被截方不保留截图；
//   - 通道一行上限是 internal/pair 的 maxLineBytes（32MB），但图片仍分块传：
//     每块 32KB 原始字节，base64 后约 43.7KB。
package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/chanio"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/screenshot"
	"github.com/klphp/lanlink/internal/settings"
)

// 通道操作名。
const (
	OpDisplays = "screen.displays"
	OpCapture  = "screen.capture"
)

// chunkSize 每块原始字节数：固定 32KB（base64 后约 43.7KB），不跟随
// chanio.ChunkSize。截屏是单张图，块大小对总耗时只差毫秒级（8 次 vs 40 次
// 往返），但分块偏移由服务端按 p.Seq * chunkSize 算，而旧客户端按 begin.Chunk
// 取 step 并有 `if step > chunkSize(旧 32KB) { step = chunkSize }` 的钳制——服务端
// 一旦改成 256KB，旧客户端 + 新服务端就会算出不一致的偏移，最后在
// len(data) != end.Size 处失败。故此处冻结 32KB，不随 chanio.ChunkSize 变；
// 文件传输 / 共享目录 / mcp 的 256KB 不受影响（那三处按 offset/seq 递增）。
// 通道单行上限仍是 internal/pair 的 maxLineBytes（32MB）。
const chunkSize = 32 * 1024

// phase 取值（沿用 file.send 的 phase 写法）。
const (
	phaseBegin = "begin"
	phaseChunk = "chunk"
	phaseEnd   = "end"
	phaseAbort = "abort"
)

// sessionTTL 一次截屏会话最长保留时间（超过就丢弃，防止会话堆积占内存）。
const sessionTTL = 2 * time.Minute

var (
	// ErrBadPayload 通道请求 / 响应不是预期的 JSON 或字段不对。
	ErrBadPayload = errors.New("err.remote.badPayload")
	// ErrNoAddr 配对记录里没有可连接地址。
	ErrNoAddr = errors.New("err.remote.noAddr")
	// ErrNoSession 对方不认识这个截屏会话 id（可能已过期或被清掉）。
	ErrNoSession = errors.New("err.remote.noSession")
	// ErrNoIdentity 发起方没有本机身份（通道跑不起来）。
	ErrNoIdentity = errors.New("err.remote.noIdentity")
)

// Display 一台对方设备的显示器（给界面 / 托盘菜单用）。
type Display struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Width   int    `json:"width"`
	Height  int    `json:"height"`
	Primary bool   `json:"primary"`
}

// payload 是 screen.capture 的请求体（screen.displays 不需要 body）。
type payload struct {
	Phase     string `json:"phase,omitempty"`
	DisplayID string `json:"displayId,omitempty"`
	CaptureID string `json:"captureId,omitempty"`
	Seq       int    `json:"seq,omitempty"`
}

type displaysResp struct {
	Displays []Display `json:"displays"`
}

type beginResp struct {
	CaptureID string `json:"captureId"`
	DisplayID string `json:"displayId"`
	Size      int    `json:"size"`
	Chunk     int    `json:"chunk"`
	Format    string `json:"format"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
}

type chunkResp struct {
	Seq   int    `json:"seq"`
	Total int    `json:"total"`
	Data  string `json:"data"`
}

type endResp struct {
	DisplayID string `json:"displayId"`
	Format    string `json:"format"`
	Width     int    `json:"width"`
	Height    int    `json:"height"`
	Size      int    `json:"size"`
}

// ── 被截方（服务端）──────────────────────────────────────────────

// ServerOptions 被截方参数。
type ServerOptions struct {
	// Service 本机截屏服务（负责权限检查、抓图、编码）。nil = 被请求时回明确错误。
	Service *screenshot.Service
	// Name 本机显示名（填进「对方设备（<名称>）的操作权限为禁止」文案里）。
	Name func() string
	// OpPerm 本机操作权限读取函数，返回 "allow" / "deny"。nil = 允许。
	OpPerm func() string
	// OnCaptureState 截屏期间状态回调：true = 正在被截屏，false = 结束恢复。
	// 在 Server 的锁内按状态变化顺序调用，回调里不得再回调 Server。
	OnCaptureState func(active bool)
	Logger         *slog.Logger
	// Now 时钟（测试注入）。
	Now func() time.Time
}

type session struct {
	data      []byte
	displayID string
	format    string
	width     int
	height    int
	created   time.Time
}

// Server 被截方的通道处理：注册 screen.displays 与 screen.capture。
type Server struct {
	svc     *screenshot.Service
	name    func() string
	opPerm  func() string
	onState func(bool)
	log     *slog.Logger
	now     func() time.Time
	idGen   func() string

	mu       sync.Mutex
	active   bool
	sessions *chanio.Sessions[*session]
}

// NewServer 构造被截方。
func NewServer(opts ServerOptions) *Server {
	log := opts.Logger
	if log == nil {
		log = slog.Default()
	}
	name := opts.Name
	if name == nil {
		name = func() string { return "本机" }
	}
	opPerm := opts.OpPerm
	if opPerm == nil {
		opPerm = func() string { return "allow" }
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	return &Server{
		svc:      opts.Service,
		name:     name,
		opPerm:   opPerm,
		onState:  opts.OnCaptureState,
		log:      log,
		now:      now,
		idGen:    newID,
		sessions: chanio.NewSessions[*session](),
	}
}

// Register 把两个操作挂到配对通道服务端上。
func (s *Server) Register(srv *pair.Server) {
	if srv == nil {
		return
	}
	srv.Handle(OpDisplays, s.handleDisplays)
	srv.Handle(OpCapture, s.handleCapture)
}

// checkPermission 按本机「操作权限」自动应答：禁止就拒绝并写清是谁被拒。
// 另外本机设置里「允许截取本机屏幕」(allowScreenCapture) 关掉时，无论对方
// 操作权限如何，一律回 err.screenshot.disabled —— 这是一道本机总闸。
func (s *Server) checkPermission() error {
	if strings.EqualFold(strings.TrimSpace(s.opPerm()), "deny") {
		return fmt.Errorf("%w：对方设备（%s）的操作权限为禁止", screenshot.ErrPermissionDenied, s.name())
	}
	if s.svc != nil && !s.svc.CaptureAllowed() {
		return fmt.Errorf("%w：本机已关闭「允许截取本机屏幕」", screenshot.ErrDisabled)
	}
	return nil
}

func (s *Server) handleDisplays(ctx context.Context, body json.RawMessage) (any, error) {
	if err := s.checkPermission(); err != nil {
		return nil, err
	}
	if s.svc == nil {
		return nil, fmt.Errorf("%w：本机截屏服务不可用", screenshot.ErrCaptureFailed)
	}
	ds, err := s.svc.Displays()
	if err != nil {
		return nil, err
	}
	out := make([]Display, 0, len(ds))
	for _, d := range ds {
		out = append(out, Display{ID: d.ID, Name: d.Name, Width: d.Width, Height: d.Height, Primary: d.Primary})
	}
	return displaysResp{Displays: out}, nil
}

func (s *Server) handleCapture(ctx context.Context, body json.RawMessage) (any, error) {
	var p payload
	if err := json.Unmarshal(body, &p); err != nil {
		return nil, fmt.Errorf("%w：%v", ErrBadPayload, err)
	}
	if err := s.checkPermission(); err != nil {
		return nil, err
	}
	switch p.Phase {
	case phaseBegin:
		return s.begin(p)
	case phaseChunk:
		return s.chunk(p)
	case phaseEnd:
		return s.end(p)
	case phaseAbort:
		return s.abort(p)
	default:
		return nil, fmt.Errorf("%w：未知 phase %q", ErrBadPayload, p.Phase)
	}
}

// begin 截一张并建立会话，返回会话 id 与总字节数。权限不足 / 全黑帧由
// screenshot.Service 回明确错误（带指引文案），这里原样往上抛。
func (s *Server) begin(p payload) (any, error) {
	if s.svc == nil {
		return nil, fmt.Errorf("%w：本机截屏服务不可用", screenshot.ErrCaptureFailed)
	}
	img, err := s.svc.Capture(p.DisplayID)
	if err != nil {
		return nil, err
	}
	// 被截方不保留这份文件：截图归发起方保存。screenshot.Service 的 Capture
	// 一定会落盘，这里读走字节后就把被截方那份删掉。
	if img.Path != "" {
		if rerr := os.Remove(img.Path); rerr != nil && !os.IsNotExist(rerr) {
			s.log.Warn("清理被截方截图失败", "path", img.Path, "err", rerr)
		}
	}
	displayID := img.DisplayID
	if strings.TrimSpace(displayID) == "" {
		displayID = p.DisplayID
	}
	id := s.idGen()
	sess := &session{
		data:      img.Data,
		displayID: displayID,
		format:    img.Format,
		width:     img.Width,
		height:    img.Height,
		created:   s.now(),
	}

	// 回调在锁内按变化顺序调用（不得再回调 Server）；只切一次图标。
	s.mu.Lock()
	s.purgeLocked()
	s.sessions.Put(id, sess)
	s.syncActiveLocked()
	s.mu.Unlock()

	return beginResp{
		CaptureID: id,
		DisplayID: displayID,
		Size:      len(img.Data),
		Chunk:     chunkSize,
		Format:    img.Format,
		Width:     img.Width,
		Height:    img.Height,
	}, nil
}

func (s *Server) chunk(p payload) (any, error) {
	s.mu.Lock()
	sess, ok := s.sessions.Get(p.CaptureID)
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w：%s", ErrNoSession, p.CaptureID)
	}
	start := p.Seq * chunkSize
	if p.Seq < 0 || start > len(sess.data) {
		return nil, fmt.Errorf("%w：seq %d 超出范围（共 %d 字节）", ErrBadPayload, p.Seq, len(sess.data))
	}
	end := start + chunkSize
	if end > len(sess.data) {
		end = len(sess.data)
	}
	return chunkResp{
		Seq:   p.Seq,
		Total: len(sess.data),
		Data:  chanio.EncodeChunk(sess.data[start:end]),
	}, nil
}

func (s *Server) end(p payload) (any, error) {
	s.mu.Lock()
	sess, ok := s.sessions.Delete(p.CaptureID)
	if ok {
		s.syncActiveLocked()
	}
	s.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%w：%s", ErrNoSession, p.CaptureID)
	}
	return endResp{
		DisplayID: sess.displayID,
		Format:    sess.format,
		Width:     sess.width,
		Height:    sess.height,
		Size:      len(sess.data),
	}, nil
}

func (s *Server) abort(p payload) (any, error) {
	s.mu.Lock()
	_, ok := s.sessions.Delete(p.CaptureID)
	if ok {
		s.syncActiveLocked()
	}
	s.mu.Unlock()
	return map[string]any{"ok": ok}, nil
}

// purgeLocked 丢掉超时会话。调用方持锁。
func (s *Server) purgeLocked() {
	// SweepIDs 按 created 判过期；删掉后不再回调（会话被删本身不改变 active
	// 之外的状态——若原先非空且全过期，下面的 syncActiveLocked 仍按 Len 合并）。
	s.sessions.SweepIDs(s.now(), sessionTTL, func(sess *session) time.Time { return sess.created })
}

// syncActiveLocked 按「是否还有会话」同步一次被截屏状态，状态变了才回调。
// 调用方持锁；回调在锁内调用以保证 true/false 的先后顺序。
func (s *Server) syncActiveLocked() {
	want := s.sessions.Len() > 0
	if want == s.active {
		return
	}
	s.active = want
	if s.onState != nil {
		s.onState(want)
	}
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 36)
	}
	return hex.EncodeToString(b[:])
}

// ── 发起方（客户端）──────────────────────────────────────────────

// Client 发起方：取对方显示器列表、发起截屏并把图片存到本机 screenshotDir。
type Client struct {
	ident *pair.Identity
	st    *settings.Store
	log   *slog.Logger
	now   func() time.Time
	// Dir 覆盖保存目录（绝对路径；测试注入，nil = 取 settings.screenshotDir）。
	Dir func() string
}

// NewClient 构造发起方。st 可空（取默认保存目录与格式）。
func NewClient(ident *pair.Identity, st *settings.Store, log *slog.Logger) *Client {
	if log == nil {
		log = slog.Default()
	}
	return &Client{ident: ident, st: st, log: log, now: time.Now}
}

// Displays 取对方设备的显示器列表。
func (c *Client) Displays(ctx context.Context, peer pair.Peer) ([]Display, error) {
	if c == nil || c.ident == nil {
		return nil, ErrNoIdentity
	}
	resp, err := c.call(ctx, peer, pair.Request{Op: OpDisplays})
	if err != nil {
		return nil, err
	}
	var out displaysResp
	if len(resp.Body) > 0 {
		if jerr := json.Unmarshal(resp.Body, &out); jerr != nil {
			return nil, fmt.Errorf("%w：响应不是合法 JSON：%v", ErrBadPayload, jerr)
		}
	}
	return out.Displays, nil
}

// Capture 让对方截取其 displayID 这一块屏幕，把图片字节拉回并在本机
// screenshotDir 原子落盘，返回保存路径。
func (c *Client) Capture(ctx context.Context, peer pair.Peer, displayID string) (string, error) {
	if c == nil || c.ident == nil {
		return "", ErrNoIdentity
	}
	displayID = strings.TrimSpace(displayID)
	if displayID == "" {
		return "", fmt.Errorf("%w：未指定显示器 ID", screenshot.ErrDisplayNotFound)
	}

	var begin beginResp
	if err := c.request(ctx, peer, OpCapture, payload{Phase: phaseBegin, DisplayID: displayID}, &begin); err != nil {
		return "", err
	}
	abort := func() {
		actx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = c.request(actx, peer, OpCapture, payload{Phase: phaseAbort, CaptureID: begin.CaptureID}, nil)
	}

	step := begin.Chunk
	if step <= 0 || step > chunkSize {
		step = chunkSize
	}
	total := begin.Size
	n := 0
	if total > 0 {
		n = (total + step - 1) / step
	}
	data := make([]byte, 0, total)
	for seq := 0; seq < n; seq++ {
		var cr chunkResp
		if err := c.request(ctx, peer, OpCapture, payload{Phase: phaseChunk, CaptureID: begin.CaptureID, Seq: seq}, &cr); err != nil {
			abort()
			return "", err
		}
		raw, derr := chanio.DecodeChunk(cr.Data)
		if derr != nil {
			abort()
			return "", fmt.Errorf("%w：分块数据不是合法 base64：%v", ErrBadPayload, derr)
		}
		data = append(data, raw...)
	}

	var end endResp
	if err := c.request(ctx, peer, OpCapture, payload{Phase: phaseEnd, CaptureID: begin.CaptureID}, &end); err != nil {
		abort()
		return "", err
	}
	if end.Size > 0 && len(data) != end.Size {
		abort()
		return "", fmt.Errorf("%w：收到 %d 字节，对方声明 %d 字节", ErrBadPayload, len(data), end.Size)
	}

	format := end.Format
	if format == "" {
		format = begin.Format
	}
	return c.save(data, format)
}

func (c *Client) request(ctx context.Context, peer pair.Peer, op string, p payload, out any) error {
	body, err := json.Marshal(p)
	if err != nil {
		return fmt.Errorf("%w：%v", ErrBadPayload, err)
	}
	resp, err := c.call(ctx, peer, pair.Request{Op: op, Body: body})
	if err != nil {
		return err
	}
	if out != nil && len(resp.Body) > 0 {
		if jerr := json.Unmarshal(resp.Body, out); jerr != nil {
			return fmt.Errorf("%w：响应不是合法 JSON：%v", ErrBadPayload, jerr)
		}
	}
	return nil
}

func (c *Client) call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error) {
	addr, err := PeerAddr(peer)
	if err != nil {
		return pair.Response{}, err
	}
	resp, cerr := pair.Call(ctx, addr, c.ident, peer, req)
	if strings.TrimSpace(resp.Error) != "" {
		return resp, remoteError(resp.Error)
	}
	if cerr != nil {
		return resp, cerr
	}
	if !resp.OK {
		return resp, errors.New("err.remote.rejected")
	}
	return resp, nil
}

// PeerAddr 配对记录里的地址（host 补上默认端口；已是 host:port 的原样用）。
func PeerAddr(p pair.Peer) (string, error) {
	raw := strings.TrimSpace(p.Addr)
	if raw == "" {
		return "", fmt.Errorf("%w：配对记录 %s 没有地址", ErrNoAddr, p.ID)
	}
	if got := pair.ResolveTrustAddr(p); got != "" {
		return got, nil
	}
	return net.JoinHostPort(raw, strconv.Itoa(pair.DefaultPort)), nil
}

// knownRemoteErrs 对方回来的错误文本按这些错误码前缀还原，保留 errors.Is 能力，
// 让调用方 / 界面能按错误码识别（permissionDenied / blackFrame …）。
var knownRemoteErrs = []error{
	screenshot.ErrPermissionDenied,
	screenshot.ErrBlackFrame,
	screenshot.ErrDisplayNotFound,
	screenshot.ErrCaptureFailed,
	screenshot.ErrSaveFailed,
	screenshot.ErrUnsupported,
}

// remoteError 把对方 Response.Error 文本还原成带错误码的 error。
func remoteError(msg string) error {
	msg = strings.TrimSpace(msg)
	for _, k := range knownRemoteErrs {
		prefix := k.Error()
		if msg == prefix {
			return k
		}
		if strings.HasPrefix(msg, prefix) {
			rest := strings.TrimLeft(strings.TrimPrefix(msg, prefix), ":： ")
			if rest == "" {
				return k
			}
			return fmt.Errorf("%w：%s", k, rest)
		}
	}
	return errors.New(msg)
}

// saveMu 串行化「判重名 + 写临时文件 + 改名」，避免同一秒两次截屏撞名。
var saveMu sync.Mutex

// save 原子落盘到本机 screenshotDir：同目录临时文件 → fsync → rename；
// 中途失败删掉临时文件，同名时加序号（Screen-… (1).png）。
func (c *Client) save(data []byte, format string) (string, error) {
	dir, norm := c.dirAndFormat()
	if strings.TrimSpace(format) == "" {
		format = norm
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("%w：创建目录失败：%v", screenshot.ErrSaveFailed, err)
	}

	saveMu.Lock()
	defer saveMu.Unlock()

	final := uniqueName(dir, fileName(c.now(), format))
	tmp, err := os.CreateTemp(dir, ".lanlink-shot-*.tmp")
	if err != nil {
		return "", fmt.Errorf("%w：创建临时文件失败：%v", screenshot.ErrSaveFailed, err)
	}
	tmpName := tmp.Name()
	drop := func() { _ = os.Remove(tmpName) }

	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		drop()
		return "", fmt.Errorf("%w：设置文件权限失败：%v", screenshot.ErrSaveFailed, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		drop()
		return "", fmt.Errorf("%w：写入失败：%v", screenshot.ErrSaveFailed, err)
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		drop()
		return "", fmt.Errorf("%w：落盘失败：%v", screenshot.ErrSaveFailed, err)
	}
	if err := tmp.Close(); err != nil {
		drop()
		return "", fmt.Errorf("%w：关闭文件失败：%v", screenshot.ErrSaveFailed, err)
	}
	if err := os.Rename(tmpName, final); err != nil {
		drop()
		return "", fmt.Errorf("%w：改名失败：%v", screenshot.ErrSaveFailed, err)
	}
	return final, nil
}

// dirAndFormat 本机 screenshotDir 与格式：settings 取，取不到用默认值。
func (c *Client) dirAndFormat() (string, string) {
	if c.Dir != nil {
		if d := strings.TrimSpace(c.Dir()); d != "" {
			return d, c.format()
		}
	}
	def := settings.Default()
	dir, format := def.ScreenshotDir, settings.FixedScreenshotFormat
	if c.st != nil {
		v, err := c.st.Get()
		if err != nil {
			c.log.Warn("读本机设置失败，截屏保存目录用默认值", "err", err)
		} else if strings.TrimSpace(v.ScreenshotDir) != "" {
			dir = v.ScreenshotDir
		}
	}
	if strings.TrimSpace(dir) == "" {
		dir = def.ScreenshotDir
	}
	return expandHome(dir), normalizeFormat(format)
}

// format 截图格式。已固定 png，不再读设置。
func (c *Client) format() string {
	return settings.FixedScreenshotFormat
}

func normalizeFormat(f string) string {
	return settings.FixedScreenshotFormat
}

func expandHome(p string) string {
	p = strings.TrimSpace(p)
	if p != "~" && !strings.HasPrefix(p, "~/") && !strings.HasPrefix(p, `~\`) {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	return filepath.Join(home, p[2:])
}

// fileName 截图文件名：Screen-YYYYMMDD-HHMMSS.<ext>（与 internal/screenshot 一致）。
func fileName(t time.Time, format string) string {
	ext := "png"
	if format == settings.FormatJPEG {
		ext = "jpg"
	}
	return "Screen-" + t.Format("20060102-150405") + "." + ext
}

// uniqueName 同名已存在时追加序号：Screen-….png → Screen-… (1).png。
func uniqueName(dir, name string) string {
	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	cand := filepath.Join(dir, name)
	for i := 1; i <= 10000; i++ {
		if _, err := os.Stat(cand); os.IsNotExist(err) {
			return cand
		}
		cand = filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, i, ext))
	}
	return filepath.Join(dir, fmt.Sprintf("%s (%d)%s", base, time.Now().UnixNano(), ext))
}
