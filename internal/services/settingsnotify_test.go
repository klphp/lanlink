package services

import (
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/settings"
)

// eventRecorder 记录 emitEvent 发出的 (name, payload)（测试用，并发安全）。
type eventRecorder struct {
	mu  sync.Mutex
	evs []recordedEvent
}

type recordedEvent struct {
	name string
	pl   string
}

func (r *eventRecorder) record(name string, payload any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	pl := ""
	if s, ok := payload.(string); ok {
		pl = s
	}
	r.evs = append(r.evs, recordedEvent{name: name, pl: pl})
}

func (r *eventRecorder) has(name, payload string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, e := range r.evs {
		if e.name == name && (payload == "" || e.pl == payload) {
			return true
		}
	}
	return false
}

func (r *eventRecorder) list() []recordedEvent {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]recordedEvent, len(r.evs))
	copy(out, r.evs)
	return out
}

// waitFor 等到 cond 为真或超时。
func waitFor(t *testing.T, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待条件超时（%v）", timeout)
}

// 通知去抖器：同设备窗口内多次变更合并成一次，窗口过后再排一次；
// 不同设备各自独立计数；发完清空待发表。
func TestSettingsNotifierDebouncesPerPeer(t *testing.T) {
	var st settingsNotifierState
	var mu sync.Mutex
	got := map[string]int{}
	st.override(60*time.Millisecond, func(p pair.Peer) error {
		mu.Lock()
		got[p.ID]++
		mu.Unlock()
		return nil
	})
	a := pair.Peer{ID: "a", Addr: "127.0.0.1:1"}
	b := pair.Peer{ID: "b", Addr: "127.0.0.1:2"}
	st.schedule([]pair.Peer{a, b}, nil)
	for i := 0; i < 5; i++ {
		st.schedule([]pair.Peer{a}, nil)
	}
	if n := st.pending(); n != 2 {
		t.Fatalf("窗口内应只有 a/b 各一个待发定时器，得 %d", n)
	}
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	if got["a"] != 1 || got["b"] != 1 {
		mu.Unlock()
		t.Fatalf("窗口内多次变更应各只发一次，得 a=%d b=%d", got["a"], got["b"])
	}
	mu.Unlock()
	if n := st.pending(); n != 0 {
		t.Fatalf("发完应清空待发表，得 %d", n)
	}
	// 窗口过了再变一次，应再发一条（不是永久抑制）。
	st.schedule([]pair.Peer{a}, nil)
	time.Sleep(300 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if got["a"] != 2 {
		t.Fatalf("窗口外应再发一次，得 a=%d", got["a"])
	}
}

// 没有配对设备时不排任何定时器（本机首次启动、还没配对）。
func TestSettingsNotifierNoPeersIsNoop(t *testing.T) {
	var st settingsNotifierState
	st.override(10*time.Millisecond, func(pair.Peer) error {
		t.Fatalf("没有设备不应调用发送")
		return nil
	})
	st.schedule(nil, nil)
	if n := st.pending(); n != 0 {
		t.Fatalf("不应有待发，得 %d", n)
	}
}

// 本机 settings 写入成功 → 触发一次对端通知；窗口内连写多次仍只发一次。
func TestLocalSettingsWriteNotifiesPairedPeerOnce(t *testing.T) {
	svc, _, _ := settingsTestPair(t, "follow", func() string { return "allow" })
	var mu sync.Mutex
	var sent []string
	svc.peerNotify.override(400*time.Millisecond, func(p pair.Peer) error {
		mu.Lock()
		sent = append(sent, p.ID)
		mu.Unlock()
		return nil
	})
	// 与 main.go 同一套接线：Store 写入回调里调 NotifyPairedPeersSettingsChanged。
	svc.settings.SetOnChange(func() { svc.NotifyPairedPeersSettingsChanged() })

	for i := 0; i < 4; i++ {
		if _, err := svc.settings.Patch(func(cur *settings.Settings) error {
			cur.DeviceName = "本机改名"
			return nil
		}); err != nil {
			t.Fatalf("Patch: %v", err)
		}
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) == 1
	})
	time.Sleep(250 * time.Millisecond)
	mu.Lock()
	n := len(sent)
	mu.Unlock()
	if n != 1 {
		t.Fatalf("去抖窗口内连续 4 次写入应只发 1 次通知，实得 %d", n)
	}
}

// RemoteSetSharedDirAccess 成功 → 发本机事件（按设备重拉 + 本机设置变了）
// 且给对方排一条 settings.changed。
func TestRemoteSetSharedDirAccessEmitsEvents(t *testing.T) {
	svc, node, id := remoteTestPair(t, func() string { return "allow" })
	addSharedDir(t, node, "ro", "a.txt", "hi")
	var mu sync.Mutex
	var sent []string
	svc.peerNotify.override(40*time.Millisecond, func(p pair.Peer) error {
		mu.Lock()
		sent = append(sent, p.ID)
		mu.Unlock()
		return nil
	})
	var evs eventRecorder
	svc.emitHook = evs.record

	ents, err := svc.RemoteSharedDirs(id)
	if err != nil || len(ents) == 0 {
		t.Fatalf("RemoteSharedDirs: %v（%d 条）", err, len(ents))
	}
	root := ents[0].Path
	if err := svc.RemoteSetSharedDirAccess(id, root, "rw"); err != nil {
		t.Fatalf("RemoteSetSharedDirAccess: %v", err)
	}
	if !evs.has(EventRemoteSettingsChanged, id) {
		t.Fatalf("成功路径应发 %s（payload=%s），实收 %v", EventRemoteSettingsChanged, id, evs.list())
	}
	if !evs.has(EventSettingsChanged, "") {
		t.Fatalf("成功路径应发 %s，实收 %v", EventSettingsChanged, evs.list())
	}
	waitFor(t, 3*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(sent) == 1 && sent[0] == id
	})
}

// RemoteSetSharedDirAccess 被拒（对方操作权限禁止）→ 也发本机事件让面板刷新，
// 且不通知对方。
func TestRemoteSetSharedDirAccessDeniedEmitsEvent(t *testing.T) {
	svc, node, id := remoteTestPair(t, func() string { return "deny" })
	addSharedDir(t, node, "ro", "a.txt", "hi")
	var mu sync.Mutex
	sent := 0
	svc.peerNotify.override(40*time.Millisecond, func(pair.Peer) error {
		mu.Lock()
		sent++
		mu.Unlock()
		return nil
	})
	var evs eventRecorder
	svc.emitHook = evs.record

	gerr := svc.RemoteSetSharedDirAccess(id, "~/share-ro", "rw")
	if gerr == nil {
		t.Fatal("对方操作权限禁止时应返回错误")
	}
	if !evs.has(EventRemoteSettingsChanged, id) {
		t.Fatalf("被拒路径也应发 %s（payload=%s），实收 %v", EventRemoteSettingsChanged, id, evs.list())
	}
	time.Sleep(200 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if sent != 0 {
		t.Fatalf("被拒时不应通知对方改过设置，实发 %d 次", sent)
	}
}
