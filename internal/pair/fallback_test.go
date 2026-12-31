package pair

import (
	"net"
	"testing"
)

// 首选端口被占时 listenWithFallback 必须改用系统分配端口，而不是失败。
func TestListenWithFallback(t *testing.T) {
	// 先占住一个端口作为「首选端口」。
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("占位监听失败：%v", err)
	}
	defer busy.Close()
	want := busy.Addr().(*net.TCPAddr).Port

	ln, got, err := listenWithFallback(want)
	if err != nil {
		t.Fatalf("回退失败：%v", err)
	}
	defer ln.Close()
	if got == want {
		t.Fatalf("应改绑可用端口，却撞上了被占的 %d", want)
	}
	if got <= 0 {
		t.Fatalf("系统分配端口无效：%d", got)
	}
	// 实际端口就是监听器返回的端口，且能在全接口上连通。
	if p := listenerPort(ln); p != got {
		t.Fatalf("端口口径不一致：返回 %d，listener %d", got, p)
	}
	c, derr := net.Dial("tcp", net.JoinHostPort("127.0.0.1", itoa(got)))
	if derr != nil {
		t.Fatalf("实际端口 %d 连不上：%v", got, derr)
	}
	_ = c.Close()

	// 首选端口空闲时应直接用首选（先用系统分配的端口找一个空闲号再释放）。
	probe, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("探测空闲端口失败：%v", err)
	}
	free := probe.Addr().(*net.TCPAddr).Port
	_ = probe.Close()
	if ln2, got2, err := listenWithFallback(free); err == nil {
		defer ln2.Close()
		if got2 != free {
			t.Fatalf("首选空闲却没用首选：want %d got %d", free, got2)
		}
	}
}

// 配对服务的首选端口被占时也必须换到可用端口，且 Port() 返回实际端口。
func TestPairingStartFallback(t *testing.T) {
	busy, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatalf("占位监听失败：%v", err)
	}
	defer busy.Close()
	want := busy.Addr().(*net.TCPAddr).Port

	ident, err := LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("身份：%v", err)
	}
	p := NewPairing(ident, nil, PairingOptions{Name: "n", Port: want})
	if err := p.Start(); err != nil {
		t.Fatalf("启动：%v", err)
	}
	defer p.Close()
	if p.Port() == want || p.Port() == 0 {
		t.Fatalf("应换到可用端口，得 %d", p.Port())
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [8]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
