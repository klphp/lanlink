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

// movingSampler 光标每被采一次就挪一格：让采集协程真的产出事件（每次 emit 都会
// 走一遍 inject.Send，从而在注入失败时触发「连续 3 次失败 → 采集协程退出」）。
type movingSampler struct {
	n int
}

func (s *movingSampler) Permission() (bool, error) { return true, nil }
func (s *movingSampler) Cursor() (int, int) {
	s.n++
	return s.n, 0
}
func (s *movingSampler) Button(int) bool            { return false }
func (s *movingSampler) KeyState(int) bool          { return false }
func (s *movingSampler) KeyName(int) (string, bool) { return "", false }

// 采集协程自己退出（连续 3 次发送失败）必须回调 onEnd：托盘靠它把勾去掉、显示原因。
// 对端地址取 127.0.0.1:1（不监听），每次 Send 立刻被拒，跑不到 5 秒的拨号超时。
func TestControlEndCallbackOnCaptureFailure(t *testing.T) {
	svc, _ := ctlTestService(t)
	peer := pair.Peer{ID: "dev-abort", Name: "Mac-B", PubKey: testPubKey, Addr: "127.0.0.1:1"}
	if err := svc.peers.Add(peer); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.ctl.sampler = &movingSampler{}

	got := make(chan ControlState, 1)
	svc.OnControlEnd(func(st ControlState) { got <- st })

	if err := svc.StartControl(peer.ID, "鼠标控制"); err != nil {
		t.Fatalf("StartControl: %v", err)
	}
	select {
	case st := <-got:
		if st.Active {
			t.Fatalf("回调里应已不是活动态：%+v", st)
		}
		if st.LastError == "" {
			t.Fatalf("回调里的 ControlState.LastError 不能为空（托盘原因行靠它）")
		}
		if st.DeviceID != peer.ID {
			t.Fatalf("回调里的 DeviceID = %q，期望 %q", st.DeviceID, peer.ID)
		}
		// 发送失败不是本机缺授权，LocalPermission 必须为 false（否则托盘原因行
		// 会变成可点、点开本机辅助功能面板）。
		if st.LocalPermission {
			t.Fatalf("发送失败不该判成本机缺授权：%+v", st)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("等不到 onEnd 回调（采集失败退出没通知托盘）")
	}
	if st := svc.ControlState(); st.Active {
		t.Fatalf("退出后控制态应已清掉：%+v", st)
	}
}

// 口径：用户主动 StopControl / 换设备不算「控制中止」，不调 onEnd。
// 托盘那边自己会刷新，走了回调反而会把一次正常停止显示成失败原因。
func TestStopControlDoesNotCallOnEnd(t *testing.T) {
	svc, _ := ctlTestService(t)
	peer := pair.Peer{ID: "dev-stop", Name: "Mac-C", PubKey: testPubKey, Addr: "127.0.0.1:1"}
	if err := svc.peers.Add(peer); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.ctl.sampler = &movingSampler{}

	called := make(chan ControlState, 4)
	svc.OnControlEnd(func(st ControlState) { called <- st })

	if err := svc.StartControl(peer.ID, "鼠标控制"); err != nil {
		t.Fatalf("StartControl: %v", err)
	}
	svc.StopControl()

	select {
	case st := <-called:
		t.Fatalf("主动停止不应回调 onEnd：%+v", st)
	case <-time.After(400 * time.Millisecond):
	}
	if st := svc.ControlState(); st.Active || st.LastError != "" {
		t.Fatalf("主动停止后状态应干净：%+v", st)
	}
}
