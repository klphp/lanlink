package main

import (
	"errors"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"
)

// fakeWindow 用嵌入接口的方式满足 application.Window 的大接口（只覆写 Name）。
type fakeWindow struct {
	application.Window
	name string
}

func (f *fakeWindow) Name() string { return f.name }

func TestResolveHostWindowUsesCurrent(t *testing.T) {
	cur := &fakeWindow{name: "settings"}
	openCalled := false
	sleeps := 0
	w, err := resolveHostWindow(hostWindowDeps{
		current: func() application.Window { return cur },
		all:     func() []application.Window { return []application.Window{&fakeWindow{name: "other"}} },
		open:    func() error { openCalled = true; return nil },
		sleep:   func(time.Duration) { sleeps++ },
	})
	if err != nil || w == nil || w.Name() != "settings" {
		t.Fatalf("want current window settings, got w=%v err=%v", w, err)
	}
	if openCalled {
		t.Fatal("有当前窗口时不应再 Open 设置窗口")
	}
	if sleeps != 0 {
		t.Fatalf("没有走轮询路径，sleeps=%d", sleeps)
	}
}

func TestResolveHostWindowFallsBackToAnyExisting(t *testing.T) {
	existing := &fakeWindow{name: "clipboard"}
	openCalled := false
	w, err := resolveHostWindow(hostWindowDeps{
		current: func() application.Window { return nil },
		all:     func() []application.Window { return []application.Window{nil, existing} },
		open:    func() error { openCalled = true; return nil },
		sleep:   func(time.Duration) {},
	})
	if err != nil || w == nil || w.Name() != "clipboard" {
		t.Fatalf("want existing window clipboard, got w=%v err=%v", w, err)
	}
	if openCalled {
		t.Fatal("已有窗口时不应 Open 设置窗口")
	}
}

func TestResolveHostWindowOpensAndPolls(t *testing.T) {
	// Open 之后窗口要等主队列派发才出现：前两次 Current 仍是 nil，第三次才出来。
	calls := 0
	opened := &fakeWindow{name: "settings"}
	sleeps := 0
	w, err := resolveHostWindow(hostWindowDeps{
		current: func() application.Window {
			calls++
			if calls > 2 {
				return opened
			}
			return nil
		},
		all:   func() []application.Window { return nil },
		open:  func() error { return nil },
		sleep: func(time.Duration) { sleeps++ },
	})
	if err != nil || w == nil || w.Name() != "settings" {
		t.Fatalf("want polled settings window, got w=%v err=%v", w, err)
	}
	if sleeps != 2 {
		t.Fatalf("want 2 polls before window appears, got %d", sleeps)
	}
	if calls != 3 {
		t.Fatalf("want 3 Current calls, got %d", calls)
	}
}

func TestResolveHostWindowOpenErrorNoWindow(t *testing.T) {
	openErr := errors.New("settings 窗口未配置")
	sleeps := 0
	w, err := resolveHostWindow(hostWindowDeps{
		current: func() application.Window { return nil },
		all:     func() []application.Window { return nil },
		open:    func() error { return openErr },
		sleep:   func(time.Duration) { sleeps++ },
	})
	if w != nil {
		t.Fatalf("三个路径都拿不到窗口时应返回 nil，got %v", w)
	}
	if !errors.Is(err, openErr) {
		t.Fatalf("Open 错误要透传，got %v", err)
	}
	if sleeps != hostWindowPollAttempts {
		t.Fatalf("want %d polls, got %d", hostWindowPollAttempts, sleeps)
	}
}

func TestResolveHostWindowNilDeps(t *testing.T) {
	// 依赖函数全为 nil（极端情况）不 panic，返回 (nil, nil)。
	w, err := resolveHostWindow(hostWindowDeps{})
	if w != nil || err != nil {
		t.Fatalf("want (nil, nil), got w=%v err=%v", w, err)
	}
}
