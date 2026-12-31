package services

import (
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/input"
	"github.com/klphp/lanlink/internal/pair"
)

// ctlSampler 控制端采样器替身：不做任何系统调用，状态由测试改写。
type ctlSampler struct {
	perm bool
	perr error
}

func (s *ctlSampler) Permission() (bool, error) { return s.perm, s.perr }
func (s *ctlSampler) Cursor() (int, int)        { return 0, 0 }
func (s *ctlSampler) Button(int) bool           { return false }
func (s *ctlSampler) KeyState(int) bool         { return false }
func (s *ctlSampler) KeyName(int) (string, bool) {
	return "", false
}

// ctlTestService 造一个能调 StartControl 的门面：有配对表、有注入发起方。
func ctlTestService(t *testing.T) (*LanlinkService, *pair.Identity) {
	t.Helper()
	svc, _, _, _ := newTestService(t)
	ident, err := pair.LoadOrCreateIdentity(t.TempDir())
	if err != nil {
		t.Fatalf("identity: %v", err)
	}
	svc.inject = input.NewClient(ident, svcQuietLog())
	return svc, ident
}

// 未配对的设备：StartControl 必须回 err.pair.notPaired，不静默什么都不做。
func TestStartControlNotPaired(t *testing.T) {
	svc, _ := ctlTestService(t)
	err := svc.StartControl("no-such-device", "键鼠控制")
	if !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("未配对设备 StartControl = %v，期望 err.pair.notPaired", err)
	}
	if st := svc.ControlState(); st.Active {
		t.Fatalf("未配对不应进入控制态：%+v", st)
	}
}

// 本机没给「辅助功能」授权：回 err.input.permissionDenied 且不进入控制态。
func TestStartControlPermissionDenied(t *testing.T) {
	svc, _ := ctlTestService(t)
	peer := pair.Peer{ID: "dev-perm", Name: "Mac-B", PubKey: testPubKey, Addr: "127.0.0.1:1"}
	if err := svc.peers.Add(peer); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.ctl.sampler = &ctlSampler{perm: false}

	err := svc.StartControl(peer.ID, "键盘控制")
	if !errors.Is(err, input.ErrPermissionDenied) {
		t.Fatalf("未授权 StartControl = %v，期望 err.input.permissionDenied", err)
	}
	if st := svc.ControlState(); st.Active {
		t.Fatalf("未授权不应进入控制态：%+v", st)
	}
}

// 控制态能起来，StopControl 幂等（连调两次不炸、不留 Active）。
func TestStopControlIdempotent(t *testing.T) {
	svc, _ := ctlTestService(t)
	peer := pair.Peer{ID: "dev-ok", Name: "Mac-B", PubKey: testPubKey, Addr: "127.0.0.1:1"}
	if err := svc.peers.Add(peer); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.ctl.sampler = &ctlSampler{perm: true}

	if err := svc.StartControl(peer.ID, "键鼠控制"); err != nil {
		t.Fatalf("StartControl: %v", err)
	}
	if st := svc.ControlState(); !st.Active || st.DeviceID != peer.ID {
		t.Fatalf("控制态不对：%+v", st)
	}

	svc.StopControl()
	svc.StopControl() // 幂等
	st := svc.ControlState()
	if st.Active || st.DeviceID != "" || st.Mode != "" {
		t.Fatalf("StopControl 后状态应清空：%+v", st)
	}
}

// 控制中切到另一台设备：旧协程退出后不能把新状态清掉（靠代次 gen）。
func TestStartControlSwitchDeviceKeepsNewState(t *testing.T) {
	svc, _ := ctlTestService(t)
	for _, id := range []string{"dev-a", "dev-b"} {
		if err := svc.peers.Add(pair.Peer{ID: id, Name: id, PubKey: testPubKey, Addr: "127.0.0.1:1"}); err != nil {
			t.Fatalf("peers.Add: %v", err)
		}
	}
	svc.ctl.sampler = &ctlSampler{perm: true}

	if err := svc.StartControl("dev-a", "键盘控制"); err != nil {
		t.Fatalf("StartControl dev-a: %v", err)
	}
	time.Sleep(30 * time.Millisecond) // 让 dev-a 的采集协程先跑起来
	if err := svc.StartControl("dev-b", "鼠标控制"); err != nil {
		t.Fatalf("StartControl dev-b: %v", err)
	}
	// 旧协程退出路径要是一刀切把状态清掉，这里就会看到 Active=false。
	if st := svc.ControlState(); !st.Active || st.DeviceID != "dev-b" {
		t.Fatalf("切设备后控制态应指向 dev-b：%+v", st)
	}
	svc.StopControl()
}

// 用真实监听地址挂一条配对记录，确认 StartControl 认的是 peers 表里的 ID。
func TestStartControlByPeerAddr(t *testing.T) {
	svc, ident := ctlTestService(t)
	srv, err := pair.NewServer(ident, svc.peers, pair.ServerOptions{Name: "dev-self", Port: -1})
	if err != nil {
		t.Fatalf("pair server: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = srv.Close() })
	peer := pair.Peer{ID: ident.ID, Name: "self", PubKey: testPubKey, Addr: "127.0.0.1:" + strconv.Itoa(srv.Port())}
	if err := svc.peers.Add(peer); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.ctl.sampler = &ctlSampler{perm: true}
	if err := svc.StartControl(peer.ID, "键盘控制"); err != nil {
		t.Fatalf("StartControl: %v", err)
	}
	svc.StopControl()
}
