package mcp

// 第二批本机工具实现：fs.tail / fs.get / fs.put / exec.bg / job.status / job.log / job.kill。
//
// 与第一批一致：只收结构化参数，不经 shell 拼接；返回结构体带 host + UTC 时间戳。
// 远程（跨机）路径的 fs.get 响应单次最多带 MaxRemoteRaw 原始字节（base64 后约 44KB，
// 低于 internal/pair 的 32MB 单行上限），调用方按 offset 续读；fs.put 的远程路径用
// phase 分块传输（见 service2.go）。job 表只在本进程内存里，重启即丢。

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	// DefaultTailLines fs.tail 未给 lines 时的默认行数。
	DefaultTailLines = 200
	// MaxTailLines fs.tail 允许的最大行数。
	MaxTailLines = 500
	// tailScanBytes fs.tail 最多从文件末尾读多少字节（超过就只扫窗口并标 truncated）。
	tailScanBytes = 1 << 20
	// DefaultGetLimit fs.get 未给 limit 时的默认字节数。
	DefaultGetLimit = 256 * 1024
	// MaxGetLimit fs.get 单次允许的最大字节数。
	MaxGetLimit = 1 << 20
	// MaxRemoteRaw 跨机单次请求 / 响应里能带的原始字节数（base64 后约 44KB，
	// 加上 JSON 字段仍远低于 internal/pair 的单行 32MB 上限）。
	MaxRemoteRaw = 32 * 1024
	// MaxPutBytes fs.put 单次允许的最大内容字节数。
	MaxPutBytes = 8 << 20
	// DefaultJobLogLimit job.log 未给 limit 时的默认字节数。
	DefaultJobLogLimit = 32 * 1024
	// MaxJobLogLimit job.log 单次允许的最大字节数（历史取 32KB，远低于通道 32MB 行上限）。
	MaxJobLogLimit = 32 * 1024
	// MaxJobOutputBytes 每个 job 最多保留多少输出字节，超出截断并标 truncated。
	MaxJobOutputBytes = 1 << 20
	// MaxFinishedJobs 已结束的 job 记录最多保留多少条，超出淘汰最旧的。
	MaxFinishedJobs = 50
	// putSessionTTL fs.put 分块会话最长保留时间，超过就丢弃并删临时文件。
	putSessionTTL = 2 * time.Minute
)

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// writeFileAtomic 同目录临时文件 → fsync → rename 原子替换，权限 perm。
// 任何一步失败都删掉临时文件，不留半个文件。
func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".lanlink-*.tmp")
	if err != nil {
		return err
	}
	tmp := f.Name()
	fail := func(e error) error {
		_ = f.Close()
		_ = os.Remove(tmp)
		return e
	}
	if _, err := f.Write(data); err != nil {
		return fail(err)
	}
	if err := f.Sync(); err != nil {
		return fail(err)
	}
	if err := f.Chmod(perm); err != nil {
		return fail(err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// FSTail 读文件末尾 N 行。文件不存在 / 不可读 / 是目录都返回点名路径的错误。
func (l *Local) FSTail(in FSTailIn) (FSTailOut, error) {
	out := FSTailOut{Host: l.Host, At: l.at(), Path: in.Path, Lines: []string{}}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	want := in.Lines
	if want <= 0 {
		want = DefaultTailLines
	}
	if want > MaxTailLines {
		want = MaxTailLines
	}
	f, err := os.Open(in.Path)
	if err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	if fi.IsDir() {
		return out, fmt.Errorf("%s：%s 是目录，不是文件", ErrFSFailed, in.Path)
	}
	out.Size = fi.Size()
	if fi.Size() == 0 {
		return out, nil
	}
	var start int64
	if fi.Size() > tailScanBytes {
		start = fi.Size() - tailScanBytes
		out.Truncated = true
	}
	if start > 0 {
		if _, err := f.Seek(start, io.SeekStart); err != nil {
			return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
		}
	}
	data, err := io.ReadAll(io.LimitReader(f, tailScanBytes))
	if err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	// 从文件中段开始时，丢掉开头那段不完整的半行。
	if start > 0 {
		if i := bytes.IndexByte(data, '\n'); i >= 0 {
			data = data[i+1:]
		} else {
			data = nil
		}
	}
	text := string(data)
	if text == "" {
		return out, nil
	}
	text = strings.TrimSuffix(text, "\n")
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimRight(lines[i], "\r")
	}
	if len(lines) > want {
		lines = lines[len(lines)-want:]
	}
	out.Lines = lines
	return out, nil
}

// FSGet 按字节区间读文件，返回 base64 数据 + 本次数据的 sha256 + 剩余字节数。
func (l *Local) FSGet(in FSGetIn) (FSGetOut, error) {
	out := FSGetOut{Host: l.Host, At: l.at(), Path: in.Path}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	offset := in.Offset
	if offset < 0 {
		offset = 0
	}
	out.Offset = offset
	limit := in.Limit
	if limit <= 0 {
		limit = DefaultGetLimit
	}
	if limit > MaxGetLimit {
		limit = MaxGetLimit
	}
	f, err := os.Open(in.Path)
	if err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	if fi.IsDir() {
		return out, fmt.Errorf("%s：%s 是目录，不是文件", ErrFSFailed, in.Path)
	}
	out.Size = fi.Size()
	if offset >= fi.Size() {
		out.Data = ""
		out.SHA256 = sha256Hex(nil)
		out.EOF = true
		return out, nil
	}
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	buf := make([]byte, limit)
	n, rerr := io.ReadFull(f, buf)
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, rerr)
	}
	data := buf[:n]
	out.Bytes = n
	out.Data = base64.StdEncoding.EncodeToString(data)
	out.SHA256 = sha256Hex(data)
	out.Remaining = fi.Size() - (offset + int64(n))
	if out.Remaining < 0 {
		out.Remaining = 0
	}
	out.EOF = out.Remaining == 0
	return out, nil
}

// putBytes 从 content / content_base64 解出要写的内容（只能给一个）。
func putBytes(in FSPutIn) ([]byte, error) {
	hasText := in.Content != ""
	hasBin := strings.TrimSpace(in.ContentBase64) != ""
	if hasText && hasBin {
		return nil, errors.New(ErrInvalidArgument + "：content 与 content_base64 只能给一个")
	}
	if hasBin {
		b, err := base64.StdEncoding.DecodeString(in.ContentBase64)
		if err != nil {
			return nil, fmt.Errorf("%s：content_base64 不是合法 base64：%v", ErrInvalidArgument, err)
		}
		return b, nil
	}
	return []byte(in.Content), nil
}

// FSPut 把内容原子写到路径（同目录临时文件 → fsync → rename，权限 0600）。
// 给了 sha256 就先校验：不符直接拒绝，不动目标文件。
func (l *Local) FSPut(in FSPutIn) (FSPutOut, error) {
	out := FSPutOut{Host: l.Host, At: l.at(), Path: in.Path}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	data, derr := putBytes(in)
	if derr != nil {
		return out, derr
	}
	if len(data) > MaxPutBytes {
		return out, fmt.Errorf("%s：内容 %d 字节，超过上限 %d", ErrTooLarge, len(data), MaxPutBytes)
	}
	sum := sha256Hex(data)
	if want := strings.ToLower(strings.TrimSpace(in.SHA256)); want != "" && want != sum {
		return out, fmt.Errorf("%s：内容 sha256 为 %s，与给定的 %s 不符，未覆盖 %s", ErrChecksumMismatch, sum, want, in.Path)
	}
	if err := writeFileAtomic(in.Path, data, 0o600); err != nil {
		return out, fmt.Errorf("%s：%s：%v", ErrFSFailed, in.Path, err)
	}
	out.Size = int64(len(data))
	out.SHA256 = sum
	return out, nil
}

// ── 后台任务（exec.bg / job.*）────────────────────────────────────

// job 一条后台任务。字段都在 jobTable.mu 保护下读写。
type job struct {
	id        string
	status    string
	rc        int
	errText   string
	startedAt time.Time
	endedAt   time.Time
	buf       []byte
	total     int
	truncated bool
	cancel    context.CancelFunc
	killed    bool
	pid       int
}

type jobTable struct {
	mu       sync.Mutex
	jobs     map[string]*job
	finished []string // 已结束 job 的 id，按结束顺序；超过 MaxFinishedJobs 淘汰最旧
	now      func() time.Time
}

func newJobTable(now func() time.Time) *jobTable {
	return &jobTable{jobs: map[string]*job{}, now: now}
}

func (t *jobTable) markFinishedLocked(id string) {
	t.finished = append(t.finished, id)
	for len(t.finished) > MaxFinishedJobs {
		old := t.finished[0]
		t.finished = t.finished[1:]
		// 只淘汰已完成记录：还在跑的不可能出现在 finished 里。
		delete(t.jobs, old)
	}
}

// jobWriter 把 stdout / stderr 合并写进 job 的输出缓冲，最多留 MaxJobOutputBytes。
type jobWriter struct {
	t *jobTable
	j *job
}

func (w *jobWriter) Write(p []byte) (int, error) {
	w.t.mu.Lock()
	defer w.t.mu.Unlock()
	w.j.total += len(p)
	if left := MaxJobOutputBytes - len(w.j.buf); left > 0 {
		if len(p) <= left {
			w.j.buf = append(w.j.buf, p...)
		} else {
			w.j.buf = append(w.j.buf, p[:left]...)
			w.j.truncated = true
		}
	} else if len(p) > 0 {
		w.j.truncated = true
	}
	return len(p), nil
}

func newJobID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("job-%d", time.Now().UnixNano())
	}
	return "job-" + hex.EncodeToString(b[:])
}

func (l *Local) table() *jobTable {
	l.jobsOnce.Do(func() { l.jobs = newJobTable(func() time.Time { return l.now() }) })
	return l.jobs
}

// ExecBG 后台起一条命令，立刻返回 job_id；输出（stdout+stderr 合并）累计上限 1MB。
func (l *Local) ExecBG(in ExecBGIn) (ExecBGOut, error) {
	out := ExecBGOut{Host: l.Host, At: l.at()}
	if len(in.Argv) == 0 || strings.TrimSpace(in.Argv[0]) == "" {
		return out, errors.New(ErrInvalidArgument + "：argv 不能为空")
	}
	t := l.table()
	ctx, cancel := context.WithCancel(context.Background())
	if in.TimeoutS > 0 {
		ctx, cancel = context.WithTimeout(context.Background(), time.Duration(in.TimeoutS)*time.Second)
	}
	cmd := exec.CommandContext(ctx, in.Argv[0], in.Argv[1:]...)
	if strings.TrimSpace(in.Cwd) != "" {
		cmd.Dir = in.Cwd
	}
	cmd.Stdin = nil
	// 子进程自成进程组：job.kill 才能连同孙进程一起终止，而不是只杀 shell。
	setProcessGroup(cmd)
	started := l.now()
	j := &job{id: newJobID(), status: StatusRunning, rc: -1, startedAt: started, cancel: cancel}
	w := &jobWriter{t: t, j: j}
	cmd.Stdout = w
	cmd.Stderr = w
	if err := cmd.Start(); err != nil {
		cancel()
		return out, fmt.Errorf("%s：%v", ErrExecFailed, err)
	}
	if cmd.Process != nil {
		j.pid = cmd.Process.Pid
	}
	t.mu.Lock()
	t.jobs[j.id] = j
	t.mu.Unlock()

	go func() {
		werr := cmd.Wait()
		t.mu.Lock()
		defer t.mu.Unlock()
		j.endedAt = l.now()
		j.cancel = nil
		switch {
		case j.killed:
			j.status = StatusFailed
			j.rc = exitCodeOr(werr, -1)
			j.errText = "已终止（job.kill）"
		case werr == nil:
			j.status = StatusDone
			j.rc = 0
		case ctx.Err() == context.DeadlineExceeded:
			j.status = StatusFailed
			j.rc = 124
			j.errText = "命令超时已终止"
		default:
			var ee *exec.ExitError
			if errors.As(werr, &ee) {
				j.status = StatusFailed
				j.rc = ee.ExitCode()
			} else {
				j.status = StatusFailed
				j.rc = -1
				j.errText = werr.Error()
			}
		}
		t.markFinishedLocked(j.id)
	}()

	out.JobID = j.id
	out.Status = StatusRunning
	out.StartedAt = started.UTC().Format(time.RFC3339Nano)
	return out, nil
}

func exitCodeOr(err error, fallback int) int {
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return fallback
}

func jobNotFound(id string) error {
	return fmt.Errorf("%s：%s（job 表只在内存里，进程重启即丢）", ErrJobNotFound, id)
}

// JobStatus 查后台任务状态。
func (l *Local) JobStatus(in JobStatusIn) (JobStatusOut, error) {
	out := JobStatusOut{Host: l.Host, At: l.at(), JobID: in.JobID}
	if strings.TrimSpace(in.JobID) == "" {
		return out, errors.New(ErrInvalidArgument + "：job_id 不能为空")
	}
	t := l.table()
	t.mu.Lock()
	defer t.mu.Unlock()
	j, ok := t.jobs[in.JobID]
	if !ok {
		return out, jobNotFound(in.JobID)
	}
	out.Status = j.status
	out.RC = j.rc
	out.Error = j.errText
	out.StartedAt = j.startedAt.UTC().Format(time.RFC3339Nano)
	if !j.endedAt.IsZero() {
		out.EndedAt = j.endedAt.UTC().Format(time.RFC3339Nano)
	}
	out.TotalBytes = j.total
	out.Truncated = j.truncated
	return out, nil
}

// JobLog 按 offset/limit 取后台任务输出的中段（stdout + stderr 合并）。
func (l *Local) JobLog(in JobLogIn) (JobLogOut, error) {
	out := JobLogOut{Host: l.Host, At: l.at(), JobID: in.JobID}
	if strings.TrimSpace(in.JobID) == "" {
		return out, errors.New(ErrInvalidArgument + "：job_id 不能为空")
	}
	offset := in.Offset
	if offset < 0 {
		offset = 0
	}
	limit := in.Limit
	if limit <= 0 {
		limit = DefaultJobLogLimit
	}
	if limit > MaxJobLogLimit {
		limit = MaxJobLogLimit
	}
	t := l.table()
	t.mu.Lock()
	defer t.mu.Unlock()
	j, ok := t.jobs[in.JobID]
	if !ok {
		return out, jobNotFound(in.JobID)
	}
	out.Offset = offset
	out.Size = len(j.buf)
	out.Truncated = j.truncated
	if offset >= len(j.buf) {
		out.EOF = true
		return out, nil
	}
	end := offset + limit
	if end > len(j.buf) {
		end = len(j.buf)
	}
	seg := j.buf[offset:end]
	// 不在多字节字符中间切断（最多退 3 字节），否则跨机 JSON 会把残片换成 U+FFFD。
	for i := 0; i < 3 && len(seg) > 0 && !utf8.Valid(seg); i++ {
		seg = seg[:len(seg)-1]
	}
	if len(seg) == 0 {
		seg = j.buf[offset:end]
	}
	out.Content = string(seg)
	out.EOF = offset+len(seg) >= len(j.buf)
	return out, nil
}

// JobKill 终止后台任务（已结束的返回 killed=false 与当前状态）。
func (l *Local) JobKill(in JobKillIn) (JobKillOut, error) {
	out := JobKillOut{Host: l.Host, At: l.at(), JobID: in.JobID}
	if strings.TrimSpace(in.JobID) == "" {
		return out, errors.New(ErrInvalidArgument + "：job_id 不能为空")
	}
	t := l.table()
	t.mu.Lock()
	defer t.mu.Unlock()
	j, ok := t.jobs[in.JobID]
	if !ok {
		return out, jobNotFound(in.JobID)
	}
	if j.status == StatusRunning {
		j.killed = true
		// 先杀整个进程组（shell 拉起的孙进程不会随 shell 一起退出，否则 Wait 会一直等），
		// 再取消 ctx（超时路径靠 ctx）。
		if j.pid > 0 {
			_ = killProcessGroup(j.pid)
		}
		if j.cancel != nil {
			j.cancel()
		}
		out.Killed = true
		out.Status = StatusRunning
		return out, nil
	}
	out.Killed = false
	out.Status = j.status
	return out, nil
}
