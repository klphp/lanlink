package pair

import (
	"crypto/tls"
	"encoding/json"
	"net"
	"strconv"
	"testing"
	"time"
)

// identify 打到可信通道端口（对端的存活探测会把 peers.json 记录的 trust 端口
// 当作候选端口先试一次）时必须按身份查询应答，不能落进「未知请求」。
// 删掉 serveConn 里 `case OpIdentify:` 分支 → 本用例会拿到 "unknown op: identify" 而失败。
func TestServerAnswersIdentifyOnTrustPort(t *testing.T) {
	ident, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	client, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("client identity: %v", err)
	}
	ps, err := OpenPeers(t.TempDir())
	if err != nil {
		t.Fatalf("peers: %v", err)
	}
	// 客户端公钥进了 peers.json，TLS 握手才会放行（可信通道只收已配对客户端）。
	if err := ps.Add(Peer{ID: client.ID, Name: "peer", PubKey: encodePub(client.PublicKey), Addr: "127.0.0.1:1"}); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	srv, err := NewServer(ident, ps, ServerOptions{Name: "本机", Port: -1})
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })

	cert, err := selfSignedCert(client, time.Now())
	if err != nil {
		t.Fatalf("client cert: %v", err)
	}
	d := &tls.Dialer{Config: &tls.Config{Certificates: []tls.Certificate{cert}, InsecureSkipVerify: true, MinVersion: tls.VersionTLS13}}
	conn, err := d.Dial("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(srv.Port())))
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte(`{"op":"identify","id":"` + client.ID + `"}` + "\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	var resp Response
	if err := json.NewDecoder(conn).Decode(&resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.OK {
		t.Fatalf("identify 应被应答，实际 error=%q", resp.Error)
	}
	if resp.ID != ident.ID || resp.Ver != ProtocolVersion {
		t.Fatalf("应答身份不符：id=%q ver=%q", resp.ID, resp.Ver)
	}
	if resp.PubKey != encodePub(ident.PublicKey) {
		t.Fatalf("应答公钥应为本机公钥，实际 %q", resp.PubKey)
	}
	if resp.TrustPort != srv.Port() {
		t.Fatalf("应答应带可信通道实际端口 %d，实际 %d", srv.Port(), resp.TrustPort)
	}
}
