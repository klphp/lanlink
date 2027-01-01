package clipboard

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// benchPeerStore 造一份与现场近似的内存历史：1 条 13MB 大图（base64 后约 17MB）
// + 37 条 175KB 图片 + 61 条短文本，合计 base64 后约 26MB、99 条。
func benchPeerStore(b *testing.B) *Store {
	b.Helper()
	entries := make([]Entry, 0, 99)
	add := func(kind string, n int, seed int) {
		e := Entry{
			ID:           newUUID(),
			Kind:         kind,
			CreatedAt:    time.Unix(1700000000+int64(len(entries)), 0).UTC(),
			SourceDevice: "bench",
		}
		if kind == KindImage {
			data := make([]byte, n)
			for i := range data {
				data[i] = byte(i*7+seed) % 251
			}
			e.Data = data
			e.Size = n
			e.Hash = HashContent(data)
		} else {
			txt := make([]byte, n)
			for i := range txt {
				txt[i] = byte('a' + (i+seed)%26)
			}
			e.Text = string(txt)
			e.Size = n
			e.Hash = HashContent(txt)
		}
		entries = append(entries, e)
	}
	add(KindImage, 13_200_000, 1)
	for i := 0; i < 37; i++ {
		add(KindImage, 175_000, i+2)
	}
	for i := 0; i < 61; i++ {
		add(KindText, 120, i+40)
	}
	return &Store{
		path:    filepath.Join(b.TempDir(), clipFile),
		limit:   DefaultLimit,
		entries: entries,
		now:     time.Now,
		newID:   newUUID,
		log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		opPerm:  func() string { return "allow" },
	}
}

// benchPusher 模拟一台「除大条目外都已经有了」的对端：digest 回 hash 列表，
// push 一律失败（模拟 15s 超时）。不保存 body，避免把桩的开销算进量测。
type benchPusher struct {
	have        []string
	pushes      int
	pushedBytes int
}

func (p *benchPusher) Call(ctx context.Context, peer pair.Peer, req pair.Request) (pair.Response, error) {
	switch req.Op {
	case OpDigest:
		body, _ := json.Marshal(digestPayload{Hashes: p.have})
		return pair.Response{OK: true, Body: body}, nil
	case OpPush:
		p.pushes++
		p.pushedBytes += len(req.Body)
		return pair.Response{}, errors.New("i/o timeout（模拟）")
	}
	return pair.Response{}, errors.New("unexpected op")
}

// BenchmarkReconcilePeerRound 量一次 reconcilePeer 的开销：对端缺一条大图，
// 修复前每轮都会 List() 全表深拷贝 + 把大图 json.Marshal 后重推。
func BenchmarkReconcilePeerRound(b *testing.B) {
	store := benchPeerStore(b)
	syn := NewSyncer(store, nil, nil, nil)
	syn.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	peer := pair.Peer{ID: "peer-1", Name: "Peer"}
	have := make([]string, 0, len(store.entries))
	for _, e := range store.entries {
		if e.Size < 1<<20 {
			have = append(have, e.Hash)
		}
	}
	p := &benchPusher{have: have}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p.pushes, p.pushedBytes = 0, 0
		syn.reconcilePeer(context.Background(), p, peer)
	}
	b.StopTimer()
	if p.pushes > 0 {
		b.Logf("每轮推送 %d 次、合计 %d 字节", p.pushes, p.pushedBytes)
	}
}
