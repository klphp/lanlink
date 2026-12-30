package mcp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// 本机工具的实现（exec / fs.stat / fs.read / fs.grep / log.read）。
//
// 所有函数都只收结构化参数，不经 shell 拼接；返回结构体里带 host + UTC 时间戳。

// 单次输出上限（本地直接返回时）。
const (
	// MaxOutputBytes stdout / stderr 各自的最大字节数，超出截断并给出原始字节数。
	MaxOutputBytes = 64 * 1024
	// DefaultReadLimit fs.read / log.read 未给 limit 时的默认字节数。
	DefaultReadLimit = 64 * 1024
	// DefaultGrepResults fs.grep 未给 max_results 时的默认条数。
	DefaultGrepResults = 200
	// DefaultExecTimeout exec 未给 timeout_s 时的默认超时。
	DefaultExecTimeout = 30 * time.Second
	// MaxExecTimeout exec 允许的最长超时（防止挂死）。
	MaxExecTimeout = 10 * time.Minute
)

// Local 本机执行器：concrete 实现，单测和跨机响应都复用它。
type Local struct {
	// Host 本机显示名，写进每个返回结构体的 host 字段。
	Host string
	// LogPath 返回本机日志文件路径；为空表示没有可读日志。
	LogPath func() string
	// Now 时钟，测试可注入。
	Now func() time.Time

	// jobs 后台任务表（exec.bg / job.*），只在第一次用时建；进程重启即丢。
	jobsOnce sync.Once
	jobs     *jobTable
}

func (l *Local) now() time.Time {
	if l.Now != nil {
		return l.Now()
	}
	return time.Now()
}

func (l *Local) at() string { return l.now().UTC().Format(time.RFC3339Nano) }

// limitWriter 只保留前 max 字节，同时统计写入总字节数。
type limitWriter struct {
	buf   bytes.Buffer
	max   int
	total int
}

func (w *limitWriter) Write(p []byte) (int, error) {
	w.total += len(p)
	if left := w.max - w.buf.Len(); left > 0 {
		if len(p) <= left {
			w.buf.Write(p)
		} else {
			w.buf.Write(p[:left])
		}
	}
	return len(p), nil
}

// Exec 按 argv 直接执行，不经 shell 拼接。argv 为空返回 err.mcp.invalidArgument。
func (l *Local) Exec(ctx context.Context, in ExecIn) (ExecOut, error) {
	out := ExecOut{Host: l.Host, At: l.at()}
	if len(in.Argv) == 0 || strings.TrimSpace(in.Argv[0]) == "" {
		return out, errors.New(ErrInvalidArgument + "：argv 不能为空")
	}
	timeout := time.Duration(in.TimeoutS) * time.Second
	if timeout <= 0 {
		timeout = DefaultExecTimeout
	}
	if timeout > MaxExecTimeout {
		timeout = MaxExecTimeout
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cctx, in.Argv[0], in.Argv[1:]...)
	if strings.TrimSpace(in.Cwd) != "" {
		cmd.Dir = in.Cwd
	}
	so := &limitWriter{max: MaxOutputBytes}
	se := &limitWriter{max: MaxOutputBytes}
	cmd.Stdout = so
	cmd.Stderr = se
	// 不设 Stdin：远端/工具调用不该等待输入。
	cmd.Stdin = nil

	err := cmd.Run()
	out.Stdout = so.buf.String()
	out.Stderr = se.buf.String()
	out.StdoutBytes = so.total
	out.StderrBytes = se.total
	out.TotalBytes = so.total + se.total
	out.Truncated = so.total > so.buf.Len() || se.total > se.buf.Len()

	if err != nil {
		if cctx.Err() == context.DeadlineExceeded {
			out.RC = 124 // 与常见 timeout(1) 口径一致
			out.Stderr = appendLine(out.Stderr, "命令超时（"+timeout.String()+"）已终止")
			return out, nil
		}
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			out.RC = ee.ExitCode()
			return out, nil
		}
		return out, fmt.Errorf("%s：%v", ErrExecFailed, err)
	}
	out.RC = 0
	return out, nil
}

func appendLine(s, line string) string {
	if s == "" {
		return line
	}
	if strings.HasSuffix(s, "\n") {
		return s + line
	}
	return s + "\n" + line
}

// FSStat 返回路径的大小、是否目录、修改时间、权限位。
func (l *Local) FSStat(in FSStatIn) (FSStatOut, error) {
	out := FSStatOut{Host: l.Host, At: l.at(), Path: in.Path}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	fi, err := os.Stat(in.Path)
	if err != nil {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, err)
	}
	out.Size = fi.Size()
	out.IsDir = fi.IsDir()
	out.ModTime = fi.ModTime().UTC().Format(time.RFC3339Nano)
	out.Mode = fi.Mode().String()
	return out, nil
}

// FSRead 按字节分页读文件。offset/limit 单位为字节；非 UTF-8 内容按字节读并标 lossy。
func (l *Local) FSRead(in FSReadIn) (FSReadOut, error) {
	out := FSReadOut{Host: l.Host, At: l.at(), Path: in.Path, Offset: in.Offset}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	if in.Offset < 0 {
		in.Offset = 0
		out.Offset = 0
	}
	limit := in.Limit
	if limit <= 0 {
		limit = DefaultReadLimit
	}
	f, err := os.Open(in.Path)
	if err != nil {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, err)
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, err)
	}
	if fi.IsDir() {
		return out, fmt.Errorf("%s：%s 是目录，不是文件", ErrFSFailed, in.Path)
	}
	out.Size = fi.Size()
	if in.Offset >= fi.Size() {
		out.Content = ""
		out.EOF = true
		return out, nil
	}
	if _, err := f.Seek(in.Offset, io.SeekStart); err != nil {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, err)
	}
	buf := make([]byte, limit)
	n, rerr := io.ReadFull(f, buf)
	buf = buf[:n]
	if rerr != nil && !errors.Is(rerr, io.EOF) && !errors.Is(rerr, io.ErrUnexpectedEOF) {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, rerr)
	}
	// 截断多字节字符末尾残片时保证不误报 lossy：尝试退回到合法 UTF-8 边界。
	out.Lossy = !utf8.Valid(buf)
	out.Content = string(buf)
	out.EOF = in.Offset+int64(n) >= fi.Size()
	return out, nil
}

// LogRead 读本机日志文件；path 留空用 LogPath()。
func (l *Local) LogRead(in FSReadIn) (FSReadOut, error) {
	if strings.TrimSpace(in.Path) == "" {
		p := ""
		if l.LogPath != nil {
			p = strings.TrimSpace(l.LogPath())
		}
		if p == "" {
			return FSReadOut{Host: l.Host, At: l.at()}, errors.New(ErrLogUnavailable + "：没有可读的日志文件")
		}
		in.Path = p
	}
	return l.FSRead(in)
}

// FSGrep 在文件或目录里按正则（RE2）逐行搜索，返回 file:line 与命中行文本。
func (l *Local) FSGrep(in FSGrepIn) (FSGrepOut, error) {
	out := FSGrepOut{Host: l.Host, At: l.at(), Matches: []GrepMatch{}}
	if strings.TrimSpace(in.Pattern) == "" {
		return out, errors.New(ErrInvalidArgument + "：pattern 不能为空")
	}
	if strings.TrimSpace(in.Path) == "" {
		return out, errors.New(ErrInvalidArgument + "：path 不能为空")
	}
	re, err := regexp.Compile(in.Pattern)
	if err != nil {
		return out, fmt.Errorf("%s：正则不合法：%v", ErrInvalidArgument, err)
	}
	max := in.MaxResults
	if max <= 0 {
		max = DefaultGrepResults
	}

	addFile := func(path string) error {
		if len(out.Matches) >= max {
			out.Truncated = true
			return fs.SkipAll
		}
		if in.Glob != "" {
			m, gerr := filepath.Match(in.Glob, filepath.Base(path))
			if gerr != nil {
				return fmt.Errorf("%s：glob 不合法：%v", ErrInvalidArgument, gerr)
			}
			if !m {
				return nil
			}
		}
		f, oerr := os.Open(path)
		if oerr != nil {
			return nil // 单个文件读不了就跳过（权限/被删）
		}
		defer f.Close()
		fi, serr := f.Stat()
		if serr != nil || fi.IsDir() {
			return nil
		}
		// 单个文件最多扫 8MB，防止把二进制大文件整篇读进来。
		const maxScan = 8 << 20
		var r io.Reader = f
		if fi.Size() > maxScan {
			r = io.LimitReader(f, maxScan)
		}
		data, _ := io.ReadAll(r)
		if bytes.IndexByte(data, 0) >= 0 {
			return nil // 含 NUL 字节按二进制跳过
		}
		lines := strings.Split(string(data), "\n")
		for i, line := range lines {
			if len(out.Matches) >= max {
				out.Truncated = true
				return fs.SkipAll
			}
			if re.MatchString(line) {
				out.Matches = append(out.Matches, GrepMatch{
					File: path,
					Line: i + 1,
					Text: strings.TrimRight(line, "\r"),
				})
			}
		}
		return nil
	}

	fi, serr := os.Stat(in.Path)
	if serr != nil {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, serr)
	}
	if !fi.IsDir() {
		if gerr := addFile(in.Path); gerr != nil && !errors.Is(gerr, fs.SkipAll) {
			return out, gerr
		}
		return out, nil
	}
	werr := filepath.WalkDir(in.Path, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == "node_modules" {
				return fs.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		return addFile(path)
	})
	if werr != nil && !errors.Is(werr, fs.SkipAll) {
		return out, fmt.Errorf("%s：%v", ErrFSFailed, werr)
	}
	return out, nil
}
