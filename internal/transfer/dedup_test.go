package transfer

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// driveToFinish 直接走 offer → chunk → finish，返回 finish 的 reply 与原始 JSON。
func driveToFinish(t *testing.T, b *node, id, name string, data []byte) (reply, map[string]any) {
	t.Helper()
	mk := func(p payload) json.RawMessage {
		raw, err := json.Marshal(p)
		if err != nil {
			t.Fatal(err)
		}
		return raw
	}
	if _, err := b.rcv.Handle(context.Background(), mk(payload{
		Phase: PhaseOffer, ID: id, Name: name, Size: int64(len(data)),
	})); err != nil {
		t.Fatalf("offer 失败：%v", err)
	}
	if _, err := b.rcv.Handle(context.Background(), mk(payload{
		Phase: PhaseChunk, ID: id, Seq: 0, Data: base64.StdEncoding.EncodeToString(data),
	})); err != nil {
		t.Fatalf("chunk 失败：%v", err)
	}
	out, err := b.rcv.Handle(context.Background(), mk(payload{Phase: PhaseFinish, ID: id}))
	if err != nil {
		t.Fatalf("finish 失败：%v", err)
	}
	rp, ok := out.(reply)
	if !ok {
		t.Fatalf("finish reply 类型不对：%T", out)
	}
	raw, _ := json.Marshal(rp)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return rp, m
}

func listNames(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// 同内容同名：已有同样内容的 a.txt，再发一次 → 不落盘，duplicate=true 回已有名。
func TestDedupSameContentSameName(t *testing.T) {
	b := newNode(t, "B")
	if err := os.MkdirAll(b.recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("same-content-1234")
	writeFile(t, b.recvDir, "a.txt", body)

	rp, m := driveToFinish(t, b, "d1", "a.txt", body)
	if !rp.Duplicate || rp.Name != "a.txt" {
		t.Fatalf("应判重复并回已有名，得 %+v", rp)
	}
	if m["duplicate"] != true {
		t.Errorf("reply JSON 应带 duplicate:true，得 %v", m)
	}
	if got := listNames(t, b.recvDir); len(got) != 1 || got[0] != "a.txt" {
		t.Errorf("不应产生新文件，目录里是 %v", got)
	}
	assertNoTemps(t, b.recvDir)
	if tr, ok := b.rcv.Get("d1"); !ok || tr.Status != StatusDone || tr.Name != "a.txt" {
		t.Errorf("接收端记录不对：%+v ok=%v", tr, ok)
	}
	if n := b.rcv.ActiveSessions(); n != 0 {
		t.Errorf("完成后不该留会话，剩 %d", n)
	}
}

// 不同内容同名：已有 a.txt 内容不同 → 照原逻辑改名 a (1).txt，不误判重复。
func TestDedupDiffContentSameName(t *testing.T) {
	b := newNode(t, "B")
	if err := os.MkdirAll(b.recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, b.recvDir, "a.txt", []byte("old-content"))

	body := []byte("new-content-zzzz")
	rp, _ := driveToFinish(t, b, "d2", "a.txt", body)
	if rp.Duplicate {
		t.Fatalf("内容不同不应判重复：%+v", rp)
	}
	if rp.Name != "a (1).txt" {
		t.Fatalf("应改名为 a (1).txt，得 %q", rp.Name)
	}
	if got, err := os.ReadFile(filepath.Join(b.recvDir, "a (1).txt")); err != nil || string(got) != string(body) {
		t.Fatalf("新文件内容不对：%q %v", got, err)
	}
	assertNoTemps(t, b.recvDir)
}

// 上次已改名成 a (1).txt：再发同名同内容 → 命中候选 a (1).txt，不再多出 a (2).txt。
func TestDedupHitsAlreadyRenamedCandidate(t *testing.T) {
	b := newNode(t, "B")
	if err := os.MkdirAll(b.recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("duplicated-body")
	writeFile(t, b.recvDir, "a.txt", []byte("first-version"))
	writeFile(t, b.recvDir, "a (1).txt", body)

	rp, _ := driveToFinish(t, b, "d3", "a.txt", body)
	if !rp.Duplicate {
		t.Fatalf("应命中已改名的 a (1).txt 判重复，得 %+v", rp)
	}
	if rp.Name != "a (1).txt" {
		t.Fatalf("应回已有文件名 a (1).txt，得 %q", rp.Name)
	}
	got := listNames(t, b.recvDir)
	if len(got) != 2 {
		t.Fatalf("不该新增文件，目录里是 %v", got)
	}
	assertNoTemps(t, b.recvDir)
}

// 大小相同但内容不同：不许误判重复（哈希必须真比）。
func TestDedupSameSizeDiffContent(t *testing.T) {
	b := newNode(t, "B")
	if err := os.MkdirAll(b.recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFile(t, b.recvDir, "a.txt", []byte("AAAA"))

	body := []byte("BBBB") // 同 4 字节，内容不同
	rp, _ := driveToFinish(t, b, "d4", "a.txt", body)
	if rp.Duplicate {
		t.Fatalf("同样大小但内容不同，不应判重复：%+v", rp)
	}
	if rp.Name != "a (1).txt" {
		t.Fatalf("应落成 a (1).txt，得 %q", rp.Name)
	}
	if got, _ := os.ReadFile(filepath.Join(b.recvDir, "a (1).txt")); string(got) != "BBBB" {
		t.Errorf("落盘内容不对：%q", got)
	}
	assertNoTemps(t, b.recvDir)
}

// 候选超过上限（20）不再往下扫：同内容只在第 21 个候选 a (20).txt 里。
func TestDedupCandidateLimit(t *testing.T) {
	b := newNode(t, "B")
	if err := os.MkdirAll(b.recvDir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := []byte("target-content")
	// name、name (1)..name (19) 都占位且内容各不相同，第 21 个候选 a (20).txt 才是同内容。
	writeFile(t, b.recvDir, "a.txt", []byte("other-0"))
	for i := 1; i <= 19; i++ {
		writeFile(t, b.recvDir, candidateNames("a.txt", i+1)[i], []byte("other-"+string(rune('a'+i))))
	}
	writeFile(t, b.recvDir, "a (20).txt", body)
	before := len(listNames(t, b.recvDir))

	rp, _ := driveToFinish(t, b, "d5", "a.txt", body)
	if rp.Duplicate {
		t.Fatalf("超过 20 个候选应停止扫描、不判重复，得 %+v", rp)
	}
	after := listNames(t, b.recvDir)
	if len(after) != before+1 {
		t.Fatalf("应落一个新文件，前 %d 后 %d：%v", before, len(after), after)
	}
	if rp.Name != "a (21).txt" {
		t.Errorf("按原改名规则应为 a (21).txt，得 %q", rp.Name)
	}
	assertNoTemps(t, b.recvDir)
}
