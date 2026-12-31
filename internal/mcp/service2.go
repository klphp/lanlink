package mcp

// 第二批工具的分发与远程通道（fs.tail / fs.put / fs.get / exec.bg / job.status / job.log / job.kill）。
//
// 远程路径与第一批一致：走 pair.Call 发一条 JSON，被请求方的 RemoteServer 按本机
// 「操作权限」先判后再执行（禁止 -> err.mcp.permissionDenied），绝不静默返回空。
// 通道单行上限见 internal/pair 的 maxLineBytes（32MB），所以：
//   - fs.get 的远程单次最多返回 MaxRemoteRaw 原始字节（调用方按 offset 续读）；
//   - fs.put 的远程路径用 phase 分块：begin（建会话 + 临时文件）→ chunk … → commit（校验 + 原子替换）。
//     commit 前任何失败都会删掉临时文件，不留半个文件。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/klphp/lanlink/internal/chanio"
)

// fs.put 远程分块的 phase（块的 base64 编解码与块大小走 internal/chanio）。
const (
	phaseBegin  = "begin"
	phaseChunk  = "chunk"
	phaseCommit = "commit"
	phaseAbort  = "abort"
)

// fsPutReq 远程 fs.put 的请求体（分块）。
type fsPutReq struct {
	Phase  string `json:"phase"`
	PutID  string `json:"putId,omitempty"`
	Path   string `json:"path,omitempty"`
	SHA256 string `json:"sha256,omitempty"`
	Size   int    `json:"size,omitempty"`
	Data   string `json:"data,omitempty"` // base64 块
}

// fsPutResp 远程 fs.put 的响应（begin / chunk 阶段）。
type fsPutResp struct {
	PutID string `json:"putId,omitempty"`
	Next  int    `json:"next,omitempty"`
}

// ── Service 侧（发起方）────────────────────────────────────────────

// FSTail 读目标设备上文件末尾 N 行（默认 200，上限 500）。
func (s *Service) FSTail(ctx context.Context, in FSTailIn) (FSTailOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSTailOut{}, err
	}
	if local {
		return s.Local.FSTail(in)
	}
	var out FSTailOut
	if err := s.caller(peer).Call(ctx, OpFSTail, in, &out); err != nil {
		return FSTailOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// FSGet 按字节区间读文件（base64 + sha256 + 剩余字节数）。
// 跨机时单次返回上限收紧到 MaxRemoteRaw（见 internal/pair 单行上限 32MB），调用方按 offset 续读。
func (s *Service) FSGet(ctx context.Context, in FSGetIn) (FSGetOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSGetOut{}, err
	}
	if local {
		return s.Local.FSGet(in)
	}
	if in.Limit <= 0 || in.Limit > MaxRemoteRaw {
		in.Limit = MaxRemoteRaw
	}
	var out FSGetOut
	if err := s.caller(peer).Call(ctx, OpFSGet, in, &out); err != nil {
		return FSGetOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// FSPut 原子写文件（0600，可选 sha256 校验；不符不覆盖）。
// 跨机时按 phase 分块传（每块 chanio.ChunkSize=256KB），对端在 commit 前校验大小与 sha256。
func (s *Service) FSPut(ctx context.Context, in FSPutIn) (FSPutOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return FSPutOut{}, err
	}
	if local {
		return s.Local.FSPut(in)
	}
	data, derr := putBytes(in)
	if derr != nil {
		return FSPutOut{}, derr
	}
	if len(data) > MaxPutBytes {
		return FSPutOut{}, fmt.Errorf("%s：内容 %d 字节，超过上限 %d", ErrTooLarge, len(data), MaxPutBytes)
	}
	want := strings.ToLower(strings.TrimSpace(in.SHA256))
	if want != "" && want != sha256Hex(data) {
		// 本地先快速失败（省一次跨机往返），对端 commit 时还会再校验一次。
		return FSPutOut{}, fmt.Errorf("%s：内容 sha256 为 %s，与给定的 %s 不符，未覆盖 %s",
			ErrChecksumMismatch, sha256Hex(data), want, in.Path)
	}
	c := s.caller(peer)
	var beg fsPutResp
	if err := c.Call(ctx, OpFSPut, fsPutReq{
		Phase: phaseBegin, Path: in.Path, SHA256: want, Size: len(data),
	}, &beg); err != nil {
		return FSPutOut{}, err
	}
	// 出错时通知对端清理会话（不覆盖原文件）。
	abort := func() {
		var x any
		_ = c.Call(ctx, OpFSPut, fsPutReq{Phase: phaseAbort, PutID: beg.PutID}, &x)
	}
	for off := 0; off < len(data); off += chanio.ChunkSize {
		end := off + chanio.ChunkSize
		if end > len(data) {
			end = len(data)
		}
		var r fsPutResp
		if err := c.Call(ctx, OpFSPut, fsPutReq{
			Phase: phaseChunk, PutID: beg.PutID, Data: chanio.EncodeChunk(data[off:end]),
		}, &r); err != nil {
			abort()
			return FSPutOut{}, err
		}
	}
	var out FSPutOut
	if err := c.Call(ctx, OpFSPut, fsPutReq{Phase: phaseCommit, PutID: beg.PutID}, &out); err != nil {
		return FSPutOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// ExecBG 在目标设备上后台起一条命令，立刻返回 job_id。
func (s *Service) ExecBG(ctx context.Context, in ExecBGIn) (ExecBGOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return ExecBGOut{}, err
	}
	if local {
		return s.Local.ExecBG(in)
	}
	var out ExecBGOut
	if err := s.caller(peer).Call(ctx, OpExecBG, in, &out); err != nil {
		return ExecBGOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// JobStatus 查后台任务状态（running / done / failed）与退出码。
func (s *Service) JobStatus(ctx context.Context, in JobStatusIn) (JobStatusOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return JobStatusOut{}, err
	}
	if local {
		return s.Local.JobStatus(in)
	}
	var out JobStatusOut
	if err := s.caller(peer).Call(ctx, OpJobStatus, in, &out); err != nil {
		return JobStatusOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// JobLog 按 offset/limit 取后台任务输出中段。
func (s *Service) JobLog(ctx context.Context, in JobLogIn) (JobLogOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return JobLogOut{}, err
	}
	if local {
		return s.Local.JobLog(in)
	}
	if in.Limit <= 0 || in.Limit > MaxJobLogLimit {
		in.Limit = MaxJobLogLimit
	}
	var out JobLogOut
	if err := s.caller(peer).Call(ctx, OpJobLog, in, &out); err != nil {
		return JobLogOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// JobKill 终止后台任务。
func (s *Service) JobKill(ctx context.Context, in JobKillIn) (JobKillOut, error) {
	peer, local, err := s.resolve(in.Node)
	if err != nil {
		return JobKillOut{}, err
	}
	if local {
		return s.Local.JobKill(in)
	}
	var out JobKillOut
	if err := s.caller(peer).Call(ctx, OpJobKill, in, &out); err != nil {
		return JobKillOut{}, err
	}
	out.Host = nameOr(out.Host, peer.Name)
	return out, nil
}

// ── RemoteServer 侧（被请求方）────────────────────────────────────

// putSession 一次远程 fs.put 的进行中会话（内存里，TTL 2 分钟）。
type putSession struct {
	path    string
	wantSHA string
	wantLen int
	tmp     string
	file    *os.File
	written int
	created time.Time
}

// putSessions RemoteServer 的 fs.put 会话表。
type putSessions struct {
	mu   sync.Mutex
	m    map[string]*putSession
	now  func() time.Time
	idFn func() string
}

func newPutSessions(now func() time.Time) *putSessions {
	if now == nil {
		now = time.Now
	}
	return &putSessions{m: map[string]*putSession{}, now: now, idFn: newPutID}
}

func newPutID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("put-%d", time.Now().UnixNano())
	}
	return "put-" + hex.EncodeToString(b[:])
}

// purgeLocked 清掉过期会话并删掉它们的临时文件。
func (p *putSessions) purgeLocked() {
	cut := p.now().Add(-putSessionTTL)
	for id, s := range p.m {
		if s.created.Before(cut) {
			_ = s.file.Close()
			_ = os.Remove(s.tmp)
			delete(p.m, id)
		}
	}
}

// closeAll 关掉并清理所有会话（测试与关停用）。
func (p *putSessions) closeAll() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, s := range p.m {
		_ = s.file.Close()
		_ = os.Remove(s.tmp)
		delete(p.m, id)
	}
}

// fsPut 处理远程 fs.put 的四个 phase。任何一步失败都清掉临时文件，不动目标文件。
func (r *RemoteServer) fsPut(_ context.Context, body json.RawMessage) (any, error) {
	req, err := decodeBody[fsPutReq](body)
	if err != nil {
		return nil, err
	}
	if r.puts == nil {
		r.putTable()
	}
	switch req.Phase {
	case phaseBegin:
		return r.putBegin(req)
	case phaseChunk:
		return r.putChunk(req)
	case phaseCommit:
		return r.putCommit(req)
	case phaseAbort:
		return r.putAbort(req)
	default:
		return nil, fmt.Errorf("%s：未知 phase %q", ErrInvalidArgument, req.Phase)
	}
}

func (r *RemoteServer) putBegin(req fsPutReq) (any, error) {
	if strings.TrimSpace(req.Path) == "" {
		return nil, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	if req.Size > MaxPutBytes {
		return nil, fmt.Errorf("%s：内容 %d 字节，超过上限 %d", ErrTooLarge, req.Size, MaxPutBytes)
	}
	dir := filepath.Dir(req.Path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("%s：%s：%v", ErrFSFailed, dir, err)
	}
	f, err := os.CreateTemp(dir, ".lanlink-put-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("%s：%s：%v", ErrFSFailed, dir, err)
	}
	_ = f.Chmod(0o600)
	p := r.puts
	p.mu.Lock()
	defer p.mu.Unlock()
	p.purgeLocked()
	id := p.idFn()
	p.m[id] = &putSession{
		path: req.Path, wantSHA: strings.ToLower(strings.TrimSpace(req.SHA256)),
		wantLen: req.Size, tmp: f.Name(), file: f, created: p.now(),
	}
	return fsPutResp{PutID: id}, nil
}

func (r *RemoteServer) putChunk(req fsPutReq) (any, error) {
	data, derr := chanio.DecodeChunk(req.Data)
	if derr != nil {
		return nil, fmt.Errorf("%s：data 不是合法 base64：%v", ErrInvalidArgument, derr)
	}
	p := r.puts
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.m[req.PutID]
	if !ok {
		return nil, fmt.Errorf("%s：put 会话 %s 不存在（可能已过期）", ErrInvalidArgument, req.PutID)
	}
	if s.written+len(data) > MaxPutBytes {
		return nil, fmt.Errorf("%s：内容超过上限 %d", ErrTooLarge, MaxPutBytes)
	}
	if _, err := s.file.Write(data); err != nil {
		return nil, fmt.Errorf("%s：写临时文件失败：%v", ErrFSFailed, err)
	}
	s.written += len(data)
	return fsPutResp{PutID: req.PutID, Next: s.written}, nil
}

// putCommit 校验大小与 sha256、fsync、改权限、原子 rename 覆盖目标文件。
func (r *RemoteServer) putCommit(req fsPutReq) (any, error) {
	p := r.puts
	p.mu.Lock()
	s, ok := p.m[req.PutID]
	if ok {
		// 会话从这里开始归 commit 独占：先摘掉，避免并发 commit 同一会话。
		delete(p.m, req.PutID)
	}
	p.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("%s：put 会话 %s 不存在（可能已过期）", ErrInvalidArgument, req.PutID)
	}
	cleanup := func() { _ = os.Remove(s.tmp) }
	if s.wantLen > 0 && s.written != s.wantLen {
		_ = s.file.Close()
		cleanup()
		return nil, fmt.Errorf("%s：收到 %d 字节，与声明的 %d 字节不符，未覆盖 %s",
			ErrChecksumMismatch, s.written, s.wantLen, s.path)
	}
	// 回读算 sha256（内容在临时文件里，最多 8MB）。
	if _, err := s.file.Seek(0, 0); err != nil {
		_ = s.file.Close()
		cleanup()
		return nil, fmt.Errorf("%s：%v", ErrFSFailed, err)
	}
	h := sha256.New()
	buf := make([]byte, 64*1024)
	for {
		n, rerr := s.file.Read(buf)
		if n > 0 {
			h.Write(buf[:n])
		}
		if rerr != nil {
			break
		}
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if s.wantSHA != "" && s.wantSHA != sum {
		_ = s.file.Close()
		cleanup()
		return nil, fmt.Errorf("%s：内容 sha256 为 %s，与给定的 %s 不符，未覆盖 %s",
			ErrChecksumMismatch, sum, s.wantSHA, s.path)
	}
	if err := s.file.Sync(); err != nil {
		_ = s.file.Close()
		cleanup()
		return nil, fmt.Errorf("%s：fsync 失败：%v", ErrFSFailed, err)
	}
	if err := s.file.Close(); err != nil {
		cleanup()
		return nil, fmt.Errorf("%s：关闭临时文件失败：%v", ErrFSFailed, err)
	}
	if err := os.Rename(s.tmp, s.path); err != nil {
		cleanup()
		return nil, fmt.Errorf("%s：%s：%v", ErrFSFailed, s.path, err)
	}
	return FSPutOut{Path: s.path, Size: int64(s.written), SHA256: sum}, nil
}

func (r *RemoteServer) putAbort(req fsPutReq) (any, error) {
	p := r.puts
	p.mu.Lock()
	defer p.mu.Unlock()
	s, ok := p.m[req.PutID]
	if !ok {
		return struct{}{}, nil
	}
	_ = s.file.Close()
	_ = os.Remove(s.tmp)
	delete(p.m, req.PutID)
	return struct{}{}, nil
}

// ── RemoteServer 的 7 个 handler ──────────────────────────────────

func (r *RemoteServer) fstail(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[FSTailIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.FSTail(in)
}

func (r *RemoteServer) fsget(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[FSGetIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.FSGet(in)
}

func (r *RemoteServer) execbg(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[ExecBGIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.ExecBG(in)
}

func (r *RemoteServer) jobstatus(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[JobStatusIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.JobStatus(in)
}

func (r *RemoteServer) joblog(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[JobLogIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.JobLog(in)
}

func (r *RemoteServer) jobkill(_ context.Context, body json.RawMessage) (any, error) {
	in, err := decodeBody[JobKillIn](body)
	if err != nil {
		return nil, err
	}
	in.Node = ""
	return r.Local.JobKill(in)
}
