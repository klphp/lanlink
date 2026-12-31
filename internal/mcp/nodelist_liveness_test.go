package mcp

import (
	"context"
	"encoding/base64"
	"net"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
)

// 复现 Windows 现场：mDNS 收不到任何应答 → 发现表是空的，设备只能从
// peers.json 里列出来（之前一律 online=false）。这里验证主动探测兜底后
// node.list 会把它报成 online=true，且 TTL 一过回到 false。
//
// 会红的改法：
//   - 删掉 Service.NodeList 里 `if !info.Online && s.Probe != nil && s.Probe(p.ID)` 那段
//     → 本用例第一处断言（期望 online=true）红；
//   - 删掉 pair.Liveness.Alive 里的 `l.now().Sub(e.at) < l.ttl` 判断（改成恒真）
//     → 本用例第二处断言（时钟推过 TTL 后期望 online=false）红。
func TestNodeListOnlineFallbackViaProbe(t *testing.T) {
	// 对端：只答 identify 的配对服务。
	dirB := filepath.Join(t.TempDir(), "nodeB")
	identB, err := pair.LoadOrCreateIdentity(dirB)
	if err != nil {
		t.Fatalf("对端身份：%v", err)
	}
	pr := pair.NewPairing(identB, nil, pair.PairingOptions{Name: "nodeB", Port: -1})
	if pr == nil {
		t.Fatal("对端配对服务构造失败")
	}
	if err := pr.Start(); err != nil {
		t.Fatalf("启动对端配对端口：%v", err)
	}
	t.Cleanup(func() { _ = pr.Close() })

	// 本机：peers.json 里有对端一条记录。
	dirA := filepath.Join(t.TempDir(), "nodeA")
	identA, err := pair.LoadOrCreateIdentity(dirA)
	if err != nil {
		t.Fatalf("本机身份：%v", err)
	}
	peersA, err := pair.OpenPeers(dirA)
	if err != nil {
		t.Fatalf("配对记录表：%v", err)
	}
	if err := peersA.Add(pair.Peer{
		ID:     identB.ID,
		Name:   "nodeB",
		PubKey: base64.StdEncoding.EncodeToString(identB.PublicKey),
		Addr:   net.JoinHostPort("127.0.0.1", strconv.Itoa(pair.DefaultPort)),
	}); err != nil {
		t.Fatalf("写配对记录：%v", err)
	}

	var off atomic.Int64
	live := pair.NewLiveness(identA, peersA, pair.LivenessOptions{
		TTL:        60 * time.Second,
		PairPortOf: func(string) int { return pr.Port() },
		Now:        func() time.Time { return time.Now().Add(time.Duration(off.Load()) * time.Second) },
	})
	live.Probe(context.Background())

	// 发现表为空（Lookup 返回空、离线），只有探测兜底可依赖。
	svc := &Service{
		Local: &Local{Host: "nodeA"},
		Peers: peersA,
		Ident: identA,
		Lookup: func(string) (string, bool) {
			return "", false
		},
		Probe: live.Alive,
	}

	findNodeB := func() NodeInfo {
		out := svc.NodeList(context.Background())
		for _, n := range out.Nodes {
			if n.ID == identB.ID {
				return n
			}
		}
		t.Fatalf("node.list 里没有对端 %s：%+v", identB.ID, out.Nodes)
		return NodeInfo{}
	}

	n := findNodeB()
	if !n.Online {
		t.Fatalf("identify 可达的已配对设备应报 online=true，实际 %+v", n)
	}
	if n.Addr == "" {
		t.Fatalf("探测兜底时地址应回落到配对记录里的地址，实际 %+v", n)
	}

	// 推过 TTL：必须回到 online=false。
	off.Add(61)
	if n2 := findNodeB(); n2.Online {
		t.Fatalf("TTL（60s）过后应回到 online=false，实际 %+v", n2)
	}
}
