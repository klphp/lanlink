package pair

import (
	"net"
	"testing"
)

// 首选端口被占时 Start 必须回退到后面的可用端口，而不是直接失败。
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
		t.Fatalf("应回退，却绑到了被占的 %d", want)
	}
	if got < want+1 || got >= want+PortFallbackSpan {
		t.Fatalf("回退端口 %d 不在 [%d, %d) 内", got, want+1, want+PortFallbackSpan)
	}

	// 首选端口空闲时应直接用首选。
	ln2, got2, err := listenWithFallback(want + 1000)
	if err != nil {
		t.Fatalf("空闲端口监听失败：%v", err)
	}
	defer ln2.Close()
	if got2 != want+1000 {
		t.Fatalf("首选空闲却回退了：want %d got %d", want+1000, got2)
	}
}

// 配对服务的首选端口被占时也必须回退，且 Port() 返回实际端口。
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
		t.Fatalf("应回退到可用端口，得 %d", p.Port())
	}
}
