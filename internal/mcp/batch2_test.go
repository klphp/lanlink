package mcp

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// pairForTest 造一条配对记录（只用于 Service 分发测试，不发网络）。
func pairForTest(id, name string) pair.Peer {
	return pair.Peer{ID: id, Name: name, PubKey: base64.StdEncoding.EncodeToString(make([]byte, 32)), Addr: "127.0.0.1:1"}
}

// ── fs.tail ──────────────────────────────────────────────────────

func TestLocalFSTail(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "app.log")
	var sb strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&sb, "line%d\n", i)
	}
	if err := os.WriteFile(p, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	l := localForTest()

	cases := []struct {
		name  string
		lines int
		want  []string
	}{
		{"默认 200 行（文件只有 10 行 → 全给）", 0, []string{"line1", "line2", "line3", "line4", "line5", "line6", "line7", "line8", "line9", "line10"}},
		{"给 3 行", 3, []string{"line8", "line9", "line10"}},
		{"给 1 行", 1, []string{"line10"}},
		{"超过文件行数", 100, []string{"line1", "line2", "line3", "line4", "line5", "line6", "line7", "line8", "line9", "line10"}},
	}
	for _, c := range cases {
		out, err := l.FSTail(FSTailIn{Path: p, Lines: c.lines})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(out.Lines) != len(c.want) {
			t.Fatalf("%s: 得到 %d 行，期望 %d 行: %v", c.name, len(out.Lines), len(c.want), out.Lines)
		}
		for i := range c.want {
			if out.Lines[i] != c.want[i] {
				t.Fatalf("%s: 第 %d 行 %q，期望 %q", c.name, i, out.Lines[i], c.want[i])
			}
		}
		if out.Size != int64(len(sb.String())) {
			t.Fatalf("%s: size=%d，期望 %d", c.name, out.Size, len(sb.String()))
		}
		if out.Host != "test-host" || out.At == "" {
			t.Fatalf("%s: 缺 host/at: %+v", c.name, out)
		}
	}
}

func TestLocalFSTailCap(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.log")
	var sb strings.Builder
	for i := 0; i < 600; i++ {
		fmt.Fprintf(&sb, "l%03d\n", i)
	}
	if err := os.WriteFile(p, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := localForTest().FSTail(FSTailIn{Path: p, Lines: 1000})
	if err != nil {
		t.Fatalf("fs.tail: %v", err)
	}
	if len(out.Lines) != MaxTailLines {
		t.Fatalf("行数=%d，期望被上限压到 %d", len(out.Lines), MaxTailLines)
	}
	if out.Lines[len(out.Lines)-1] != "l599" {
		t.Fatalf("最后一行=%q，期望 l599", out.Lines[len(out.Lines)-1])
	}
	if out.Truncated {
		t.Fatal("文件只有 4KB，不该标 truncated")
	}
}

func TestLocalFSTailMissingFileNamesPath(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nope.log")
	_, err := localForTest().FSTail(FSTailIn{Path: p})
	if err == nil {
		t.Fatal("文件不存在应报错")
	}
	if !strings.Contains(err.Error(), ErrFSFailed) || !strings.Contains(err.Error(), p) {
		t.Fatalf("错误里应带错误码 %s 与路径 %s，实际: %v", ErrFSFailed, p, err)
	}
	// 目录不是文件
	if _, err := localForTest().FSTail(FSTailIn{Path: t.TempDir()}); err == nil || !strings.Contains(err.Error(), ErrFSFailed) {
		t.Fatalf("目录应返回 %s，实际 %v", ErrFSFailed, err)
	}
	if _, err := localForTest().FSTail(FSTailIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 path 应返回 %s，实际 %v", ErrInvalidArgument, err)
	}
}

func TestLocalFSTailWindowTruncated(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "huge.log")
	// 2.2MB 文件，超过 tailScanBytes(1MB)：只扫末尾窗口并标 truncated。
	var sb strings.Builder
	for sb.Len() < 2*1024*1024+100*1024 {
		sb.WriteString("0123456789012345678901234567890123456789012345678901234567890\n")
	}
	if err := os.WriteFile(p, []byte(sb.String()), 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := localForTest().FSTail(FSTailIn{Path: p, Lines: 5})
	if err != nil {
		t.Fatalf("fs.tail: %v", err)
	}
	if !out.Truncated {
		t.Fatal("超过扫描窗口应标 truncated=true")
	}
	if len(out.Lines) != 5 {
		t.Fatalf("行数=%d，期望 5", len(out.Lines))
	}
	// 窗口边界上的那条半行必须被丢掉：剩下的每行都应完整（长度一致，不含残片）。
	for i, ln := range out.Lines {
		if len(ln) != len(out.Lines[0]) {
			t.Fatalf("第 %d 行长度 %d 与其它行 %d 不一致（疑似半截行）: %q", i, len(ln), len(out.Lines[0]), ln)
		}
	}
}

// ── fs.put ───────────────────────────────────────────────────────

func TestLocalFSPutAtomic(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "sub", "conf.json")
	out, err := localForTest().FSPut(FSPutIn{Path: p, Content: `{"a":1}`})
	if err != nil {
		t.Fatalf("fs.put: %v", err)
	}
	got, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != `{"a":1}` {
		t.Fatalf("写入内容=%q", got)
	}
	sum := sha256.Sum256([]byte(`{"a":1}`))
	if out.SHA256 != hex.EncodeToString(sum[:]) {
		t.Fatalf("返回 sha256=%q 不对", out.SHA256)
	}
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("权限=%v，期望 0600", fi.Mode().Perm())
	}
	// 不留临时文件
	ents, _ := os.ReadDir(filepath.Dir(p))
	for _, e := range ents {
		if strings.HasSuffix(e.Name(), ".tmp") || strings.HasPrefix(e.Name(), ".lanlink-") {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}
}

func TestLocalFSPutChecksumMismatchKeepsOld(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "data.txt")
	if err := os.WriteFile(p, []byte("old-content"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := localForTest().FSPut(FSPutIn{Path: p, Content: "new-content", SHA256: "deadbeef"})
	if err == nil || !strings.Contains(err.Error(), ErrChecksumMismatch) {
		t.Fatalf("sha256 不符应返回 %s，实际 %v", ErrChecksumMismatch, err)
	}
	got, _ := os.ReadFile(p)
	if string(got) != "old-content" {
		t.Fatalf("sha 不符时不该覆盖原文件，现在: %q", got)
	}
	// 正确 sha 时覆盖
	sum := sha256.Sum256([]byte("new-content"))
	if _, err := localForTest().FSPut(FSPutIn{
		Path: p, Content: "new-content", SHA256: hex.EncodeToString(sum[:]),
	}); err != nil {
		t.Fatalf("sha 正确时应成功: %v", err)
	}
	got, _ = os.ReadFile(p)
	if string(got) != "new-content" {
		t.Fatalf("应已覆盖为 new-content，现在: %q", got)
	}
}

func TestLocalFSPutBase64AndArgCheck(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "bin.dat")
	raw := []byte{0x00, 0x01, 0xff, 0xfe}
	if _, err := localForTest().FSPut(FSPutIn{
		Path: p, ContentBase64: base64.StdEncoding.EncodeToString(raw),
	}); err != nil {
		t.Fatalf("fs.put base64: %v", err)
	}
	got, _ := os.ReadFile(p)
	if !bytes.Equal(got, raw) {
		t.Fatalf("二进制内容不一致: %x", got)
	}
	// 同时给 content 与 content_base64 → invalidArgument
	if _, err := localForTest().FSPut(FSPutIn{Path: p, Content: "a", ContentBase64: "YQ=="}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("同时给两种内容应报 %s，实际 %v", ErrInvalidArgument, err)
	}
	if _, err := localForTest().FSPut(FSPutIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 path 应报 %s，实际 %v", ErrInvalidArgument, err)
	}
}

// ── fs.get ───────────────────────────────────────────────────────

func TestLocalFSGetPagingContinue(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "blob.bin")
	data := []byte("0123456789abcdefghij") // 20 字节
	if err := os.WriteFile(p, data, 0o600); err != nil {
		t.Fatal(err)
	}
	l := localForTest()

	// 分 4 段续读（每段 6 字节），拼起来应等于原文。
	var joined []byte
	offset := int64(0)
	for i := 0; i < 10; i++ {
		out, err := l.FSGet(FSGetIn{Path: p, Offset: offset, Limit: 6})
		if err != nil {
			t.Fatalf("fs.get offset=%d: %v", offset, err)
		}
		if out.Size != int64(len(data)) {
			t.Fatalf("size=%d，期望 %d", out.Size, len(data))
		}
		chunk, derr := base64.StdEncoding.DecodeString(out.Data)
		if derr != nil {
			t.Fatalf("data 不是合法 base64: %v", derr)
		}
		if out.Bytes != len(chunk) {
			t.Fatalf("bytes=%d 与解码长度 %d 不一致", out.Bytes, len(chunk))
		}
		sum := sha256.Sum256(chunk)
		if out.SHA256 != hex.EncodeToString(sum[:]) {
			t.Fatalf("sha256 与本次数据不符")
		}
		if out.Remaining != int64(len(data))-offset-int64(len(chunk)) {
			t.Fatalf("remaining=%d 不对（offset=%d len=%d）", out.Remaining, offset, len(chunk))
		}
		joined = append(joined, chunk...)
		offset += int64(len(chunk))
		if out.EOF {
			break
		}
	}
	if string(joined) != string(data) {
		t.Fatalf("续读拼起来=%q，期望 %q", joined, data)
	}

	// 越界读 → eof 且空数据
	out, err := l.FSGet(FSGetIn{Path: p, Offset: 100})
	if err != nil {
		t.Fatalf("越界 fs.get: %v", err)
	}
	if !out.EOF || out.Data != "" || out.Bytes != 0 {
		t.Fatalf("越界应为 eof 且空: %+v", out)
	}
}

func TestLocalFSGetLimitCapAndErrors(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "big.bin")
	big := bytes.Repeat([]byte("x"), MaxGetLimit+5000)
	if err := os.WriteFile(p, big, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := localForTest().FSGet(FSGetIn{Path: p, Limit: 10 * MaxGetLimit})
	if err != nil {
		t.Fatalf("fs.get: %v", err)
	}
	if out.Bytes != MaxGetLimit {
		t.Fatalf("bytes=%d，期望被压到上限 %d", out.Bytes, MaxGetLimit)
	}
	if out.Remaining != 5000 {
		t.Fatalf("remaining=%d，期望 5000", out.Remaining)
	}
	if _, err := localForTest().FSGet(FSGetIn{Path: filepath.Join(dir, "nope")}); err == nil || !strings.Contains(err.Error(), ErrFSFailed) {
		t.Fatalf("不存在的文件应报 %s，实际 %v", ErrFSFailed, err)
	}
	if _, err := localForTest().FSGet(FSGetIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 path 应报 %s，实际 %v", ErrInvalidArgument, err)
	}
}

// ── exec.bg / job.* ──────────────────────────────────────────────

func waitJob(t *testing.T, l *Local, id string, want string) JobStatusOut {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		st, err := l.JobStatus(JobStatusIn{JobID: id})
		if err != nil {
			t.Fatalf("job.status: %v", err)
		}
		if st.Status == want {
			return st
		}
		if time.Now().After(deadline) {
			t.Fatalf("job %s 状态 %q，等不到 %q", id, st.Status, want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestLocalExecBGStatusLogKill(t *testing.T) {
	l := localForTest()
	out, err := l.ExecBG(ExecBGIn{Argv: []string{"/bin/sh", "-c", "echo start-here; sleep 30"}})
	if err != nil {
		t.Fatalf("exec.bg: %v", err)
	}
	if out.JobID == "" || out.Status != StatusRunning {
		t.Fatalf("exec.bg 返回不对: %+v", out)
	}
	// 等 "start-here" 出现在输出里（不阻塞地轮询 job.log）。
	gotStart := false
	for i := 0; i < 200; i++ {
		lg, lerr := l.JobLog(JobLogIn{JobID: out.JobID})
		if lerr != nil {
			t.Fatalf("job.log: %v", lerr)
		}
		if strings.Contains(lg.Content, "start-here") {
			gotStart = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !gotStart {
		t.Fatal("job.log 里等不到 start-here")
	}
	st, err := l.JobStatus(JobStatusIn{JobID: out.JobID})
	if err != nil {
		t.Fatalf("job.status: %v", err)
	}
	if st.Status != StatusRunning {
		t.Fatalf("status=%q，期望 running", st.Status)
	}
	k, err := l.JobKill(JobKillIn{JobID: out.JobID})
	if err != nil {
		t.Fatalf("job.kill: %v", err)
	}
	if !k.Killed {
		t.Fatal("job.kill 应返回 killed=true")
	}
	st = waitJob(t, l, out.JobID, StatusFailed)
	if st.Error == "" {
		t.Fatal("被终止的任务应带 error 文案")
	}
	// 已结束再 kill → killed=false，不报错。
	k2, err := l.JobKill(JobKillIn{JobID: out.JobID})
	if err != nil {
		t.Fatalf("重复 job.kill: %v", err)
	}
	if k2.Killed {
		t.Fatal("已结束的任务再 kill 应返回 killed=false")
	}
}

func TestLocalExecBGDoneAndLogMiddle(t *testing.T) {
	l := localForTest()
	dir := t.TempDir()
	p := filepath.Join(dir, "out.txt")
	// 写 300 行 "L000..."，再正常退出。
	script := fmt.Sprintf("i=0; while [ $i -lt 300 ]; do printf 'line-%%03d\\n' $i; i=$((i+1)); done > %s; cat %s", p, p)
	out, err := l.ExecBG(ExecBGIn{Argv: []string{"/bin/sh", "-c", script}})
	if err != nil {
		t.Fatalf("exec.bg: %v", err)
	}
	st := waitJob(t, l, out.JobID, StatusDone)
	if st.RC != 0 {
		t.Fatalf("rc=%d，期望 0（err=%s）", st.RC, st.Error)
	}
	if st.EndedAt == "" {
		t.Fatal("done 后应有 ended_at")
	}
	lg, err := l.JobLog(JobLogIn{JobID: out.JobID, Offset: 0, Limit: 40})
	if err != nil {
		t.Fatalf("job.log: %v", err)
	}
	if !strings.Contains(lg.Content, "line-000") {
		t.Fatalf("head 段=%q", lg.Content)
	}
	if lg.Size <= 40 {
		t.Fatalf("size=%d，期望大于 limit", lg.Size)
	}
	// 取中段：offset 应原样生效
	mid, err := l.JobLog(JobLogIn{JobID: out.JobID, Offset: 100, Limit: 12})
	if err != nil {
		t.Fatalf("job.log 中段: %v", err)
	}
	if mid.Offset != 100 {
		t.Fatalf("offset=%d，期望 100", mid.Offset)
	}
	if len(mid.Content) == 0 || mid.Size != lg.Size {
		t.Fatalf("中段读取不对: %+v", mid)
	}
	// 越界 offset → eof
	tail, err := l.JobLog(JobLogIn{JobID: out.JobID, Offset: lg.Size + 10})
	if err != nil {
		t.Fatalf("job.log 越界: %v", err)
	}
	if !tail.EOF || tail.Content != "" {
		t.Fatalf("越界应为 eof 且空: %+v", tail)
	}
}

func TestLocalExecBGTruncatedOutput(t *testing.T) {
	// 输出超过 MaxJobOutputBytes（1MB）→ truncated=true，缓冲被压在 1MB。
	l := localForTest()
	script := "i=0; while [ $i -lt 2100 ]; do printf '%01023d\\n' 0; i=$((i+1)); done"
	out, err := l.ExecBG(ExecBGIn{Argv: []string{"/bin/sh", "-c", script}})
	if err != nil {
		t.Fatalf("exec.bg: %v", err)
	}
	st := waitJob(t, l, out.JobID, StatusDone)
	if !st.Truncated {
		t.Fatalf("输出 %d 字节，应标 truncated=true", st.TotalBytes)
	}
	if st.TotalBytes <= MaxJobOutputBytes {
		t.Fatalf("total_bytes=%d，期望大于上限 %d", st.TotalBytes, MaxJobOutputBytes)
	}
	lg, err := l.JobLog(JobLogIn{JobID: out.JobID, Offset: 0, Limit: MaxJobLogLimit})
	if err != nil {
		t.Fatalf("job.log: %v", err)
	}
	if lg.Size != MaxJobOutputBytes {
		t.Fatalf("缓冲大小=%d，期望被压在 %d", lg.Size, MaxJobOutputBytes)
	}
	if !lg.Truncated {
		t.Fatal("job.log 也应带 truncated=true")
	}
}

func TestJobNotFoundAndArgs(t *testing.T) {
	l := localForTest()
	if _, err := l.JobStatus(JobStatusIn{JobID: "job-nope"}); err == nil || !strings.Contains(err.Error(), ErrJobNotFound) {
		t.Fatalf("未知 job 应报 %s，实际 %v", ErrJobNotFound, err)
	}
	if _, err := l.JobLog(JobLogIn{JobID: "job-nope"}); err == nil || !strings.Contains(err.Error(), ErrJobNotFound) {
		t.Fatalf("未知 job 的 job.log 应报 %s，实际 %v", ErrJobNotFound, err)
	}
	if _, err := l.JobKill(JobKillIn{JobID: "job-nope"}); err == nil || !strings.Contains(err.Error(), ErrJobNotFound) {
		t.Fatalf("未知 job 的 job.kill 应报 %s，实际 %v", ErrJobNotFound, err)
	}
	if _, err := l.JobStatus(JobStatusIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 job_id 应报 %s，实际 %v", ErrInvalidArgument, err)
	}
	if _, err := l.ExecBG(ExecBGIn{}); err == nil || !strings.Contains(err.Error(), ErrInvalidArgument) {
		t.Fatalf("空 argv 应报 %s，实际 %v", ErrInvalidArgument, err)
	}
}

func TestJobTableEvictsOldestFinished(t *testing.T) {
	l := localForTest()
	// 跑 60 个立刻结束的任务：超出 MaxFinishedJobs(50) 后淘汰最旧的。
	var ids []string
	for i := 0; i < MaxFinishedJobs+10; i++ {
		out, err := l.ExecBG(ExecBGIn{Argv: []string{"/bin/sh", "-c", "exit 0"}})
		if err != nil {
			t.Fatalf("exec.bg: %v", err)
		}
		ids = append(ids, out.JobID)
		waitJob(t, l, out.JobID, StatusDone)
	}
	tb := l.table()
	tb.mu.Lock()
	n := len(tb.jobs)
	tb.mu.Unlock()
	if n > MaxFinishedJobs {
		t.Fatalf("job 表 %d 条，期望不超过 %d 条", n, MaxFinishedJobs)
	}
	if _, err := l.JobStatus(JobStatusIn{JobID: ids[0]}); err == nil {
		t.Fatal("最旧的已完成记录应已被淘汰")
	}
	if _, err := l.JobStatus(JobStatusIn{JobID: ids[len(ids)-1]}); err != nil {
		t.Fatalf("最新的记录不该被淘汰: %v", err)
	}
}

func TestJobConcurrentAccess(t *testing.T) {
	l := localForTest()
	out, err := l.ExecBG(ExecBGIn{Argv: []string{"/bin/sh", "-c", "i=0; while [ $i -lt 100 ]; do echo x; i=$((i+1)); done"}})
	if err != nil {
		t.Fatalf("exec.bg: %v", err)
	}
	done := make(chan struct{})
	for i := 0; i < 8; i++ {
		go func() {
			defer func() { done <- struct{}{} }()
			for j := 0; j < 50; j++ {
				_, _ = l.JobStatus(JobStatusIn{JobID: out.JobID})
				_, _ = l.JobLog(JobLogIn{JobID: out.JobID})
			}
		}()
	}
	for i := 0; i < 8; i++ {
		<-done
	}
	waitJob(t, l, out.JobID, StatusDone)
}

// ── Service 分发：未知 node / 远程禁止 / 远程可用 ─────────────────

func TestServiceSecondBatchUnknownNode(t *testing.T) {
	svc := &Service{
		Local: localForTest(),
		Peers: peersWith(t, pairForTest("peer-1", "dev-a")),
		NewCaller: func(pair.Peer) Caller {
			return &fakeCaller{}
		},
	}
	ctx := context.Background()
	type call func() error
	calls := map[string]call{
		"fs.tail": func() error { _, err := svc.FSTail(ctx, FSTailIn{Node: "nope", Path: "/x"}); return err },
		"fs.put":  func() error { _, err := svc.FSPut(ctx, FSPutIn{Node: "nope", Path: "/x", Content: "a"}); return err },
		"fs.get":  func() error { _, err := svc.FSGet(ctx, FSGetIn{Node: "nope", Path: "/x"}); return err },
		"exec.bg": func() error { _, err := svc.ExecBG(ctx, ExecBGIn{Node: "nope", Argv: []string{"true"}}); return err },
		"job.status": func() error {
			_, err := svc.JobStatus(ctx, JobStatusIn{Node: "nope", JobID: "j"})
			return err
		},
		"job.log": func() error { _, err := svc.JobLog(ctx, JobLogIn{Node: "nope", JobID: "j"}); return err },
		"job.kill": func() error {
			_, err := svc.JobKill(ctx, JobKillIn{Node: "nope", JobID: "j"})
			return err
		},
	}
	for name, fn := range calls {
		err := fn()
		if err == nil {
			t.Fatalf("%s: 未知 node 应报错", name)
		}
		if !strings.Contains(err.Error(), ErrUnknownNode) {
			t.Fatalf("%s: 错误应含 %s，实际 %v", name, ErrUnknownNode, err)
		}
	}
}

// 远程路径的分页/参数是否原样传到对端（用假 Caller，不发网络）。
func TestServiceSecondBatchForwardsParams(t *testing.T) {
	fc := &fakeCaller{}
	svc := &Service{
		Local: localForTest(),
		Peers: peersWith(t, pairForTest("peer-1", "dev-a")),
		NewCaller: func(pair.Peer) Caller {
			return fc
		},
	}
	ctx := context.Background()
	if _, err := svc.FSTail(ctx, FSTailIn{Node: "dev-a", Path: "/tmp/a.log", Lines: 42}); err != nil {
		t.Fatalf("FSTail: %v", err)
	}
	if fc.op != OpFSTail {
		t.Fatalf("op=%q，期望 %q", fc.op, OpFSTail)
	}
	var ti FSTailIn
	_ = json.Unmarshal(fc.body, &ti)
	if ti.Lines != 42 || ti.Path != "/tmp/a.log" {
		t.Fatalf("fs.tail 参数没原样传到对端: %+v", ti)
	}

	if _, err := svc.FSGet(ctx, FSGetIn{Node: "dev-a", Path: "/tmp/b.bin", Offset: 4096, Limit: 2048}); err != nil {
		t.Fatalf("FSGet: %v", err)
	}
	if fc.op != OpFSGet {
		t.Fatalf("op=%q，期望 %q", fc.op, OpFSGet)
	}
	var gi FSGetIn
	_ = json.Unmarshal(fc.body, &gi)
	if gi.Offset != 4096 || gi.Limit != 2048 {
		t.Fatalf("fs.get 分页参数没原样传到对端: %+v", gi)
	}

	// 跨机 fs.get 的 limit 超过 MaxRemoteRaw 时压到 MaxRemoteRaw（通道单行上限）。
	if _, err := svc.FSGet(ctx, FSGetIn{Node: "dev-a", Path: "/tmp/b.bin", Limit: MaxGetLimit}); err != nil {
		t.Fatalf("FSGet 大 limit: %v", err)
	}
	_ = json.Unmarshal(fc.body, &gi)
	if gi.Limit != MaxRemoteRaw {
		t.Fatalf("跨机 limit=%d，期望压到 %d", gi.Limit, MaxRemoteRaw)
	}

	if _, err := svc.JobLog(ctx, JobLogIn{Node: "dev-a", JobID: "job-1", Offset: 100, Limit: 4096}); err != nil {
		t.Fatalf("JobLog: %v", err)
	}
	if fc.op != OpJobLog {
		t.Fatalf("op=%q，期望 %q", fc.op, OpJobLog)
	}
	var ji JobLogIn
	_ = json.Unmarshal(fc.body, &ji)
	if ji.Offset != 100 || ji.Limit != 4096 || ji.JobID != "job-1" {
		t.Fatalf("job.log 参数没原样传到对端: %+v", ji)
	}
}

// 被请求方操作权限为禁止：第二批 7 个工具全部返回明确拒绝（不是超时/空结果）。
func TestRemoteSecondBatchDeniedByOpPermission(t *testing.T) {
	lb := newLoopback(t, "deny")
	svc := lb.service()
	ctx := context.Background()
	type call func() error
	calls := map[string]call{
		"fs.tail": func() error {
			_, err := svc.FSTail(ctx, FSTailIn{Node: "nodeB", Path: "/etc/hosts"})
			return err
		},
		"fs.put": func() error {
			_, err := svc.FSPut(ctx, FSPutIn{Node: "nodeB", Path: filepath.Join(t.TempDir(), "x"), Content: "a"})
			return err
		},
		"fs.get": func() error { _, err := svc.FSGet(ctx, FSGetIn{Node: "nodeB", Path: "/etc/hosts"}); return err },
		"exec.bg": func() error {
			_, err := svc.ExecBG(ctx, ExecBGIn{Node: "nodeB", Argv: []string{"/bin/echo", "x"}})
			return err
		},
		"job.status": func() error {
			_, err := svc.JobStatus(ctx, JobStatusIn{Node: "nodeB", JobID: "job-x"})
			return err
		},
		"job.log": func() error { _, err := svc.JobLog(ctx, JobLogIn{Node: "nodeB", JobID: "job-x"}); return err },
		"job.kill": func() error {
			_, err := svc.JobKill(ctx, JobKillIn{Node: "nodeB", JobID: "job-x"})
			return err
		},
	}
	for name, fn := range calls {
		err := fn()
		if err == nil {
			t.Fatalf("%s: 对端操作权限为禁止时应拒绝", name)
		}
		if !strings.Contains(err.Error(), ErrPermissionDenied) {
			t.Fatalf("%s: 错误应含 %s，实际 %v", name, ErrPermissionDenied, err)
		}
		if !strings.Contains(err.Error(), "操作权限为禁止") {
			t.Fatalf("%s: 文案应写明原因，实际 %v", name, err)
		}
	}
}

// 真实回环 + 允许：fs.put 分块 -> fs.get 续读 -> fs.tail -> exec.bg/job.*。
func TestRemoteSecondBatchAllowed(t *testing.T) {
	lb := newLoopback(t, "allow")
	svc := lb.service()
	ctx := context.Background()
	dirB := t.TempDir()
	target := filepath.Join(dirB, "remote-data.bin")

	// 100KB 内容：超过 MaxRemoteRaw(32KB)，必须分 4 块传。
	payload := bytes.Repeat([]byte("lanlink-"), 12100) // 84700 字节
	if len(payload) <= 2*MaxRemoteRaw {
		t.Fatalf("测试内容 %d 字节，不够触发分块", len(payload))
	}
	sum := sha256.Sum256(payload)
	put, err := svc.FSPut(ctx, FSPutIn{
		Node: "nodeB", Path: target, ContentBase64: base64.StdEncoding.EncodeToString(payload),
		SHA256: hex.EncodeToString(sum[:]),
	})
	if err != nil {
		t.Fatalf("跨机 fs.put: %v", err)
	}
	if put.Size != int64(len(payload)) {
		t.Fatalf("跨机 fs.put 返回 size=%d，期望 %d", put.Size, len(payload))
	}
	got, err := os.ReadFile(target)
	if err != nil {
		t.Fatalf("读对端文件: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("跨机写入内容不一致：%d 字节 vs %d 字节", len(got), len(payload))
	}
	// 对端不该留下临时文件
	ents, _ := os.ReadDir(dirB)
	for _, e := range ents {
		if strings.HasPrefix(e.Name(), ".lanlink-") {
			t.Fatalf("对端残留临时文件: %s", e.Name())
		}
	}

	// fs.get 续读：跨机单次最多 MaxRemoteRaw，循环拿到全部。
	var joined []byte
	off := int64(0)
	for i := 0; i < 20; i++ {
		g, gerr := svc.FSGet(ctx, FSGetIn{Node: "nodeB", Path: target, Offset: off})
		if gerr != nil {
			t.Fatalf("跨机 fs.get offset=%d: %v", off, gerr)
		}
		chunk, derr := base64.StdEncoding.DecodeString(g.Data)
		if derr != nil {
			t.Fatalf("跨机 fs.get data 不是合法 base64: %v", derr)
		}
		if g.Bytes > MaxRemoteRaw {
			t.Fatalf("跨机单次返回 %d 字节，超过上限 %d", g.Bytes, MaxRemoteRaw)
		}
		joined = append(joined, chunk...)
		off += int64(len(chunk))
		if g.EOF {
			break
		}
	}
	if !bytes.Equal(joined, payload) {
		t.Fatalf("跨机续读拼起来 %d 字节，与原文 %d 字节不一致", len(joined), len(payload))
	}

	// fs.tail
	tf := filepath.Join(dirB, "lines.txt")
	if err := os.WriteFile(tf, []byte("a\nb\nc\nd\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tail, err := svc.FSTail(ctx, FSTailIn{Node: "nodeB", Path: tf, Lines: 2})
	if err != nil {
		t.Fatalf("跨机 fs.tail: %v", err)
	}
	if len(tail.Lines) != 2 || tail.Lines[0] != "c" || tail.Lines[1] != "d" {
		t.Fatalf("跨机 fs.tail 结果不对: %+v", tail.Lines)
	}
	if tail.Host != "nodeB" {
		t.Fatalf("跨机 host=%q，期望 nodeB", tail.Host)
	}

	// exec.bg → job.status → job.log → job.kill
	bg, err := svc.ExecBG(ctx, ExecBGIn{Node: "nodeB", Argv: []string{"/bin/sh", "-c", "echo remote-bg; sleep 30"}})
	if err != nil {
		t.Fatalf("跨机 exec.bg: %v", err)
	}
	if bg.JobID == "" || bg.Host != "nodeB" {
		t.Fatalf("跨机 exec.bg 返回不对: %+v", bg)
	}
	// 轮询 job.log 等输出（job 表在对端内存里，这里用同一个 id 查）。
	gotOut := false
	for i := 0; i < 200; i++ {
		lg, lerr := svc.JobLog(ctx, JobLogIn{Node: "nodeB", JobID: bg.JobID})
		if lerr != nil {
			t.Fatalf("跨机 job.log: %v", lerr)
		}
		if strings.Contains(lg.Content, "remote-bg") {
			gotOut = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !gotOut {
		t.Fatal("跨机 job.log 里等不到 remote-bg")
	}
	st, err := svc.JobStatus(ctx, JobStatusIn{Node: "nodeB", JobID: bg.JobID})
	if err != nil {
		t.Fatalf("跨机 job.status: %v", err)
	}
	if st.Status != StatusRunning {
		t.Fatalf("跨机 job.status=%q，期望 running", st.Status)
	}
	kl, err := svc.JobKill(ctx, JobKillIn{Node: "nodeB", JobID: bg.JobID})
	if err != nil {
		t.Fatalf("跨机 job.kill: %v", err)
	}
	if !kl.Killed {
		t.Fatal("跨机 job.kill 应返回 killed=true")
	}

	// 跨机 sha256 不符：拒绝且不覆盖对端已有文件。
	keep := filepath.Join(dirB, "keep.txt")
	if err := os.WriteFile(keep, []byte("keep-me"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.FSPut(ctx, FSPutIn{Node: "nodeB", Path: keep, Content: "new", SHA256: "deadbeef"}); err == nil || !strings.Contains(err.Error(), ErrChecksumMismatch) {
		t.Fatalf("跨机 sha 不符应报 %s，实际 %v", ErrChecksumMismatch, err)
	}
	if b, _ := os.ReadFile(keep); string(b) != "keep-me" {
		t.Fatalf("sha 不符时不该覆盖对端文件，现在: %q", b)
	}
}

var _ = errors.New
