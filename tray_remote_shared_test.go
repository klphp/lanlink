package main

import (
	"sync"
	"testing"
	"time"

	"github.com/klphp/lanlink/internal/pair"
	"github.com/klphp/lanlink/internal/services"
	"github.com/klphp/lanlink/internal/shared"
)

// waitFor 等条件成立（异步拉取是 goroutine）。
func waitFor(t *testing.T, d time.Duration, cond func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return true
		}
		time.Sleep(5 * time.Millisecond)
	}
	return cond()
}

// 在线且缓存里没有的设备会被拉一次并写进缓存；缓存命中的不再拉；离线设备的
// 缓存会被清掉（下次上线重新拉）。
func TestTrayRemoteSharedRefreshAndCache(t *testing.T) {
	c := newTrayRemoteShared()
	var mu sync.Mutex
	calls := map[string]int{}
	fetch := func(id string) ([]shared.Entry, error) {
		mu.Lock()
		calls[id]++
		mu.Unlock()
		return []shared.Entry{{Path: `D:\Files`, Access: "rw"}}, nil
	}
	devices := []services.Device{{ID: "a", Online: true, Paired: true}}
	peers := []pair.Peer{{ID: "a", Name: "WIN"}, {ID: "b", Name: "离线机"}}
	var notified int
	var nmu sync.Mutex
	notify := func() {
		nmu.Lock()
		notified++
		nmu.Unlock()
	}

	c.refresh(devices, peers, fetch, notify)
	if !waitFor(t, time.Second, func() bool { _, ok := c.snapshot()["a"]; return ok }) {
		t.Fatal("应拉到 a 的共享目录并写缓存")
	}
	snap := c.snapshot()
	if len(snap["a"]) != 1 || snap["a"][0].Path != `D:\Files` || snap["a"][0].Access != "rw" {
		t.Fatalf("缓存内容不对：%+v", snap["a"])
	}
	if _, ok := snap["b"]; ok {
		t.Error("离线设备不该被拉取、也不该进缓存")
	}
	if !waitFor(t, time.Second, func() bool { nmu.Lock(); defer nmu.Unlock(); return notified > 0 }) {
		t.Error("拉取成功后应触发重画回调")
	}

	// 缓存命中：再刷新一轮不重复拉。
	c.refresh(devices, peers, fetch, notify)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	if calls["a"] != 1 {
		t.Errorf("缓存命中不应再拉，实际拉 %d 次", calls["a"])
	}
	mu.Unlock()

	// 设备离线：缓存被清掉。
	c.refresh([]services.Device{{ID: "a", Online: false, Paired: true}}, peers, fetch, notify)
	if _, ok := c.snapshot()["a"]; ok {
		t.Error("设备离线后缓存应被清掉")
	}
}

// 拉取失败只记一次，退避窗口（30 秒）内不重试；窗口过了再试。
func TestTrayRemoteSharedBackoffAfterFailure(t *testing.T) {
	c := newTrayRemoteShared()
	now := time.Unix(1_700_000_000, 0)
	c.now = func() time.Time { return now }

	var mu sync.Mutex
	calls := 0
	fetch := func(id string) ([]shared.Entry, error) {
		mu.Lock()
		calls++
		mu.Unlock()
		return nil, errFake
	}
	devices := []services.Device{{ID: "a", Online: true, Paired: true}}
	peers := []pair.Peer{{ID: "a", Name: "WIN"}}

	c.refresh(devices, peers, fetch, nil)
	if !waitFor(t, time.Second, func() bool { return c.failedAt("a") }) {
		t.Fatal("失败后应记一次失败时间")
	}
	if c.snapshot() != nil {
		t.Error("失败不该写缓存")
	}

	// 退避窗口内（+5s、+29s）不重试。
	now = now.Add(5 * time.Second)
	c.refresh(devices, peers, fetch, nil)
	now = now.Add(24 * time.Second)
	c.refresh(devices, peers, fetch, nil)
	time.Sleep(30 * time.Millisecond)
	mu.Lock()
	got := calls
	mu.Unlock()
	if got != 1 {
		t.Fatalf("退避窗口内不应重试，实际拉 %d 次", got)
	}

	// 过了 30 秒窗口再试一次。
	now = now.Add(2 * time.Second)
	c.refresh(devices, peers, fetch, nil)
	if !waitFor(t, time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return calls == 2
	}) {
		mu.Lock()
		t.Errorf("退避窗口过后应重试，实际拉 %d 次", calls)
		mu.Unlock()
	}
}

var errFake = fakeErr("连不上")

type fakeErr string

func (e fakeErr) Error() string { return string(e) }

// failedAt 测试用：看这台设备有没有失败退避记录。
func (c *trayRemoteShared) failedAt(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.failAt[id]
	return ok
}
