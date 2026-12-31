package chanio_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net"
	"strconv"
	"sync"
	"testing"

	"github.com/klphp/lanlink/internal/chanio"
	"github.com/klphp/lanlink/internal/pair"
)

// 本基准量「同样把一段数据分块走可信通道上行」在不同 ChunkSize 下的吞吐：
// 每块照真实调用点的形状发一条通道请求（JSON 里带 base64 的 data 字段），
// 服务端解 base64 并累加字节数。只比 ChunkSize，不改线协议字段。
func benchChunkUpload(b *testing.B, chunkSize, total int) {
	serverIdent, err := pair.LoadOrCreateIdentity(b.TempDir())
	if err != nil {
		b.Fatalf("server identity: %v", err)
	}
	clientIdent, err := pair.LoadOrCreateIdentity(b.TempDir())
	if err != nil {
		b.Fatalf("client identity: %v", err)
	}
	peers, err := pair.OpenPeers(b.TempDir())
	if err != nil {
		b.Fatalf("peers: %v", err)
	}
	if err := peers.Add(pair.Peer{ID: clientIdent.ID, Name: "client", PubKey: base64.StdEncoding.EncodeToString(clientIdent.PublicKey), Addr: "127.0.0.1:1"}); err != nil {
		b.Fatalf("peers.Add: %v", err)
	}
	srv, err := pair.NewServer(serverIdent, peers, pair.ServerOptions{Name: "server", Port: -1})
	if err != nil {
		b.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		b.Fatalf("Start: %v", err)
	}
	b.Cleanup(func() { _ = srv.Close() })

	var mu sync.Mutex
	var got int64
	srv.Handle("bench.chunk", func(_ context.Context, body json.RawMessage) (any, error) {
		var req struct {
			Seq  int    `json:"seq"`
			Data string `json:"data"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			return nil, err
		}
		raw, derr := chanio.DecodeChunk(req.Data)
		if derr != nil {
			return nil, derr
		}
		mu.Lock()
		got += int64(len(raw))
		mu.Unlock()
		return map[string]int{"bytes": len(raw)}, nil
	})

	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port()))
	peer := pair.Peer{
		ID:     serverIdent.ID,
		Name:   "server",
		PubKey: base64.StdEncoding.EncodeToString(serverIdent.PublicKey),
		Addr:   addr,
	}
	ctx := context.Background()
	payload := make([]byte, total)
	for i := range payload {
		payload[i] = byte(i)
	}
	splits := chanio.Split(total, chunkSize)

	b.SetBytes(int64(total))
	b.ResetTimer()
	for n := 0; n < b.N; n++ {
		for _, sp := range splits {
			data := payload[sp[0]:sp[1]]
			body, _ := json.Marshal(struct {
				Seq  int    `json:"seq"`
				Data string `json:"data"`
			}{Seq: n, Data: chanio.EncodeChunk(data)})
			resp, cerr := pair.Call(ctx, addr, clientIdent, peer, pair.Request{Op: "bench.chunk", Body: body})
			if cerr != nil {
				b.Fatalf("call: %v", cerr)
			}
			if !resp.OK {
				b.Fatalf("resp not ok: %s", resp.Error)
			}
		}
	}
	b.StopTimer()
	mu.Lock()
	defer mu.Unlock()
	if got != int64(total)*int64(b.N) {
		b.Fatalf("server got %d bytes, want %d", got, int64(total)*int64(b.N))
	}
}

const benchTotal = 4 << 20 // 单轮 4MB

func BenchmarkChunkUpload32K(b *testing.B)  { benchChunkUpload(b, 32*1024, benchTotal) }
func BenchmarkChunkUpload256K(b *testing.B) { benchChunkUpload(b, 256*1024, benchTotal) }
