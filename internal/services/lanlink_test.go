package services

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/klphp/lanlink/internal/clipboard"
	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
	"github.com/klphp/lanlink/internal/transfer"
)

// newTestService 只构造不依赖网络与真实系统剪贴板的那几层：
// 设置、剪贴板历史、配对表、发送端。发现层给 nil（List 时按空处理）。
// testPubKey 32 字节全 1 的公钥（base64），只为满足配对记录的格式校验；
// 这里的用例不发网络请求，私钥对不上无所谓。
var testPubKey = base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1}, ed25519.PublicKeySize))

func newTestService(t *testing.T) (*LanlinkService, *settings.Store, *clipboard.Store, *pair.Peers) {
	t.Helper()
	dir := t.TempDir()
	st, err := settings.New(dir)
	if err != nil {
		t.Fatalf("settings.New: %v", err)
	}
	clip, err := clipboard.New(dir, settings.Default().ClipboardLimit)
	if err != nil {
		t.Fatalf("clipboard.New: %v", err)
	}
	peers, err := pair.OpenPeers(dir)
	if err != nil {
		t.Fatalf("pair.OpenPeers: %v", err)
	}
	sender := transfer.NewSender(nil, peers, transfer.SenderOptions{})
	return NewLanlinkService(st, nil, clip, nil, sender, peers), st, clip, peers
}

func TestGetSettingsReturnsDefaults(t *testing.T) {
	svc, _, _, _ := newTestService(t)
	got, err := svc.GetSettings()
	if err != nil {
		t.Fatalf("GetSettings: %v", err)
	}
	if want := settings.Default(); got != want {
		t.Fatalf("默认值不对：got %+v want %+v", got, want)
	}
}

func TestUpdateSettingsValidatesAndAppliesLimit(t *testing.T) {
	svc, st, clip, _ := newTestService(t)

	v := settings.Default()
	v.OpPermission = settings.OpPermissionDeny
	v.DeviceName = "updated"
	if err := svc.UpdateSettings(v); err != nil {
		t.Fatalf("UpdateSettings: %v", err)
	}
	got, err := st.Get()
	if err != nil {
		t.Fatalf("st.Get: %v", err)
	}
	if got.OpPermission != settings.OpPermissionDeny || got.DeviceName != "updated" {
		t.Fatalf("写入没生效：%+v", got)
	}
	if got.ClipboardLimit != settings.FixedClipboardLimit || clip.Limit() != settings.FixedClipboardLimit {
		t.Fatalf("剪贴板上限应固定为 %d：settings=%d clip=%d",
			settings.FixedClipboardLimit, got.ClipboardLimit, clip.Limit())
	}

	bad := settings.Default()
	bad.OpPermission = "maybe"
	if err := svc.UpdateSettings(bad); !errors.Is(err, ErrSettingsUpdateFailed) {
		t.Fatalf("非法取值应返回 ErrSettingsUpdateFailed，got %v", err)
	}
}

func TestClipboardPassthrough(t *testing.T) {
	svc, _, clip, _ := newTestService(t)

	e1, _, err := clip.Add(clipboard.KindText, []byte("a"), "self")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	e2, _, err := clip.Add(clipboard.KindText, []byte("b"), "self")
	if err != nil {
		t.Fatalf("Add: %v", err)
	}
	if n := len(svc.ListClipboard()); n != 2 {
		t.Fatalf("ListClipboard 条数不对：%d", n)
	}

	if err := svc.SetClipboardLocked(e1.ID, true); err != nil {
		t.Fatalf("SetClipboardLocked: %v", err)
	}
	if err := svc.ClearClipboard(); err != nil {
		t.Fatalf("ClearClipboard: %v", err)
	}
	left := svc.ListClipboard()
	if len(left) != 1 || left[0].ID != e1.ID || !left[0].Locked {
		t.Fatalf("清空应只留锁定条目：%+v", left)
	}

	if err := svc.RemoveClipboard(e2.ID); !errors.Is(err, ErrClipboardNotFound) {
		t.Fatalf("删不存在的条目应返回 ErrClipboardNotFound，got %v", err)
	}
	if err := svc.RemoveClipboard(e1.ID); err != nil {
		t.Fatalf("RemoveClipboard: %v", err)
	}
}

func TestListDevicesMergesDiscoveryAndPeers(t *testing.T) {
	svc, _, _, peers := newTestService(t)

	if err := peers.Add(pair.Peer{ID: "peer-1", Name: "Beta", PubKey: testPubKey, Addr: "192.168.10.12:47531"}); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	list := svc.ListDevices()
	if len(list) != 1 {
		t.Fatalf("应列出 1 台已配对但未被发现的设备：%+v", list)
	}
	if list[0].ID != "peer-1" || !list[0].Paired || list[0].Online {
		t.Fatalf("没被发现的配对设备应 paired=true online=false：%+v", list[0])
	}
	if list[0].Addr != "192.168.10.12:47531" {
		t.Fatalf("addr 不对：%q", list[0].Addr)
	}
}

func TestListDevicesPriorityAndSort(t *testing.T) {
	svc, _, _, peers := newTestService(t)

	for _, p := range []pair.Peer{
		{ID: "peer-b", Name: "Beta", PubKey: testPubKey, Addr: "192.168.10.12:47531"},
		{ID: "peer-a", Name: "Alpha", PubKey: testPubKey, Addr: "192.168.10.13:47531"},
	} {
		if err := peers.Add(p); err != nil {
			t.Fatalf("peers.Add: %v", err)
		}
	}
	list := svc.ListDevices()
	if len(list) != 2 {
		t.Fatalf("应列出 2 台：%+v", list)
	}
	if list[0].ID != "peer-a" || list[1].ID != "peer-b" {
		t.Fatalf("应按名字排序：%+v", list)
	}
	for _, d := range list {
		if d.Online {
			t.Fatalf("未被发现的设备应为 offline：%+v", d)
		}
		if !d.Paired {
			t.Fatalf("配对表里的设备应 paired=true：%+v", d)
		}
	}
}

func TestNilDiscoveryStillListsPeers(t *testing.T) {
	svc, _, _, peers := newTestService(t)
	if err := peers.Add(pair.Peer{ID: "peer-1", Name: "Alpha", PubKey: testPubKey}); err != nil {
		t.Fatalf("peers.Add: %v", err)
	}
	svc.disc = nil
	if got := svc.ListDevices(); len(got) != 1 {
		t.Fatalf("发现层为 nil 时仍应列出已配对设备：%+v", got)
	}
}

func TestSendFileRejectsUnpairedDevice(t *testing.T) {
	svc, _, _, _ := newTestService(t)

	_, err := svc.SendFile("nobody", []string{"/tmp/x"})
	if !errors.Is(err, ErrDeviceNotPaired) {
		t.Fatalf("未配对设备应返回 ErrDeviceNotPaired，got %v", err)
	}
	if errors.Is(err, transfer.ErrDenied) {
		t.Fatalf("未配对不该报成权限拒绝：%v", err)
	}
}

func TestNilComponentsReturnUnavailable(t *testing.T) {
	svc := NewLanlinkService(nil, nil, nil, nil, nil, nil)
	if _, err := svc.GetSettings(); !errors.Is(err, ErrSettingsUnavailable) {
		t.Fatalf("got %v", err)
	}
	if err := svc.UpdateSettings(settings.Default()); !errors.Is(err, ErrSettingsUnavailable) {
		t.Fatalf("got %v", err)
	}
	if err := svc.RemoveClipboard("x"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if err := svc.ClearClipboard(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if err := svc.SetClipboardLocked("x", true); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if _, err := svc.SendFile("x", []string{"/tmp/x"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
	if got := svc.ListDevices(); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
	if got := svc.ListClipboard(); len(got) != 0 {
		t.Fatalf("got %+v", got)
	}
}

// TestScreenshotUnavailable 没有挂截屏组件时，两个新方法回 err.lanlink.unavailable。
func TestScreenshotUnavailable(t *testing.T) {
	svc := NewLanlinkService(nil, nil, nil, nil, nil, nil)
	if _, err := svc.CaptureRemote("dev-1", "d1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("CaptureRemote 应回 unavailable，得到 %v", err)
	}
	if _, err := svc.RemoteDisplays("dev-1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("RemoteDisplays 应回 unavailable，得到 %v", err)
	}
}
