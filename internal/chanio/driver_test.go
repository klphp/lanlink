package chanio

import (
	"bytes"
	"errors"
	"io"
	"testing"
	"time"
)

func TestSessionsPutGetDeleteSweep(t *testing.T) {
	type sess struct {
		id       string
		lastSeen time.Time
	}
	s := NewSessions[*sess]()
	base := time.Unix(1000, 0)
	old := &sess{id: "a", lastSeen: base}
	s.Put("a", old)
	s.Put("b", &sess{id: "b", lastSeen: base.Add(time.Second)})
	if s.Len() != 2 {
		t.Fatalf("Len=%d want 2", s.Len())
	}
	// 同 id 再 Put → 返回旧值、顺序不重复
	prev, replaced := s.Put("a", &sess{id: "a", lastSeen: base.Add(2 * time.Second)})
	if !replaced || prev != old {
		t.Fatalf("Put 同 id 应返回旧值且 replaced=true，得到 %v %v", prev, replaced)
	}
	if got, ok := s.Get("a"); !ok || got.lastSeen != base.Add(2*time.Second) {
		t.Fatalf("Get 拿到旧值：%v %v", got, ok)
	}
	// Sweep：只删超时的
	ids := s.SweepIDs(base.Add(4*time.Second), 2*time.Second, func(v *sess) time.Time { return v.lastSeen })
	if len(ids) != 1 || ids[0] != "b" {
		t.Fatalf("SweepIDs=%v want [b]", ids)
	}
	if _, ok := s.Get("b"); ok {
		t.Fatal("b 应已被删")
	}
	if _, ok := s.Get("a"); !ok {
		t.Fatal("a 不应被删")
	}
	// Delete
	if v, ok := s.Delete("a"); !ok || v.id != "a" {
		t.Fatalf("Delete 返回 %v %v", v, ok)
	}
	if s.Len() != 0 {
		t.Fatalf("Len=%d want 0", s.Len())
	}
	// idle<=0 不清理
	s.Put("c", &sess{id: "c", lastSeen: base})
	if ids := s.SweepIDs(base.Add(time.Hour), 0, func(v *sess) time.Time { return v.lastSeen }); len(ids) != 0 {
		t.Fatalf("idle=0 不应清理，得到 %v", ids)
	}
}

func TestTooLargeAndChunkCodec(t *testing.T) {
	if TooLarge(10, 0) || TooLarge(10, 10) || !TooLarge(11, 10) {
		t.Fatal("TooLarge 边界不对")
	}
	data := []byte("hello chanio")
	if got, err := DecodeChunk(EncodeChunk(data)); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("编解码往返失败：%q %v", got, err)
	}
	if _, err := DecodeChunk("%%%"); !errors.Is(err, ErrBadChunk) {
		t.Fatalf("非法 base64 应返回 ErrBadChunk，得到 %v", err)
	}
}

func TestSendChunksInOrderAndOnAbort(t *testing.T) {
	data := bytes.Repeat([]byte("x"), 100)
	var got []int
	var sizes []int
	var joined []byte
	sent, err := Send(bytes.NewReader(data), 32, func(seq int, b []byte) error {
		got = append(got, seq)
		sizes = append(sizes, len(b))
		joined = append(joined, b...)
		return nil
	}, nil)
	if err != nil || sent != 100 || !bytes.Equal(joined, data) {
		t.Fatalf("Send sent=%d err=%v joined=%d", sent, err, len(joined))
	}
	if len(sizes) != 4 || sizes[0] != 32 || sizes[3] != 4 {
		t.Fatalf("分块大小 %v want [32 32 32 4]", sizes)
	}
	for i, s := range got {
		if s != i {
			t.Fatalf("seq 应为递增 0..n，得到 %v", got)
		}
	}

	// 空输入：一块都不发
	n, err := Send(bytes.NewReader(nil), 32, func(int, []byte) error {
		t.Fatal("空输入不应发块")
		return nil
	}, nil)
	if err != nil || n != 0 {
		t.Fatalf("空输入 sent=%d err=%v", n, err)
	}

	// 第二块失败 → 调一次 abort，返回已发字节
	aborted := 0
	boom := errors.New("boom")
	sent, err = Send(bytes.NewReader(data), 32, func(seq int, _ []byte) error {
		if seq == 1 {
			return boom
		}
		return nil
	}, func() { aborted++ })
	if !errors.Is(err, boom) || sent != 32 || aborted != 1 {
		t.Fatalf("失败时 sent=%d err=%v aborted=%d", sent, err, aborted)
	}

	// 读本地失败也 abort
	aborted = 0
	_, err = Send(errReader{}, 16, func(int, []byte) error { return nil }, func() { aborted++ })
	if err == nil || aborted != 1 {
		t.Fatalf("读失败应 abort 一次，err=%v aborted=%d", err, aborted)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrClosedPipe }
