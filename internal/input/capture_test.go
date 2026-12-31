package input

import (
	"context"
	"sync"
	"testing"
	"time"
)

// fakeSampler 假采样器：状态由测试改写。
type fakeSampler struct {
	mu   sync.Mutex
	x, y int
	left bool
	keys map[int]bool
}

func (f *fakeSampler) Permission() (bool, error) { return true, nil }

func (f *fakeSampler) Cursor() (int, int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.x, f.y
}

func (f *fakeSampler) Button(btn int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if btn == 0 {
		return f.left
	}
	return false
}

func (f *fakeSampler) KeyState(code int) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.keys[code]
}

func (f *fakeSampler) KeyName(code int) (string, bool) {
	if code == 0 {
		return "a", true
	}
	return "", false
}

func (f *fakeSampler) set(fn func(*fakeSampler)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func waitEvent(t *testing.T, ch <-chan Event, want string) Event {
	t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case ev := <-ch:
			if ev.Type == want {
				return ev
			}
		case <-deadline:
			t.Fatalf("等不到事件 %s", want)
		}
	}
}

func TestCaptureEmitsEdges(t *testing.T) {
	fs := &fakeSampler{keys: map[int]bool{}}
	c := NewCapture(fs, ModeBoth, nil)
	c.poll = 2 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan Event, 64)
	go func() { _ = c.Run(ctx, func(ev Event) error { events <- ev; return nil }) }()
	// 等 Run 采完基线再改状态（否则基线就是新值，检不出边沿）。
	time.Sleep(30 * time.Millisecond)

	fs.set(func(f *fakeSampler) { f.x, f.y = 10, 20 })
	ev := waitEvent(t, events, EventMoveTo)
	if ev.X != 10 || ev.Y != 20 {
		t.Fatalf("moveTo 坐标不对：%+v", ev)
	}
	fs.set(func(f *fakeSampler) { f.left = true })
	waitEvent(t, events, EventMouseDown)
	fs.set(func(f *fakeSampler) { f.left = false })
	waitEvent(t, events, EventMouseUp)
	fs.set(func(f *fakeSampler) { f.keys[0] = true })
	ev = waitEvent(t, events, EventKeyDown)
	if ev.Key != "a" {
		t.Fatalf("keyDown 键名不对：%+v", ev)
	}
	fs.set(func(f *fakeSampler) { f.keys[0] = false })
	waitEvent(t, events, EventKeyUp)
}

func TestCaptureModeFilter(t *testing.T) {
	fs := &fakeSampler{keys: map[int]bool{}}
	c := NewCapture(fs, ModeKeyboard, nil)
	c.poll = 2 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan Event, 64)
	go func() { _ = c.Run(ctx, func(ev Event) error { events <- ev; return nil }) }()
	time.Sleep(30 * time.Millisecond)

	fs.set(func(f *fakeSampler) { f.x, f.y = 33, 44; f.left = true })
	select {
	case ev := <-events:
		t.Fatalf("键盘模式下不该发鼠标事件：%+v", ev)
	case <-time.After(30 * time.Millisecond):
	}
	fs.set(func(f *fakeSampler) { f.keys[0] = true })
	waitEvent(t, events, EventKeyDown)
}

func TestCaptureStopsOnCancel(t *testing.T) {
	fs := &fakeSampler{keys: map[int]bool{}}
	c := NewCapture(fs, ModeBoth, nil)
	c.poll = 2 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Run(ctx, func(Event) error { return nil }) }()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("取消时应返回 nil：%v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ctx 取消后 Run 没退出")
	}
}

func TestParseControlMode(t *testing.T) {
	cases := map[string]ControlMode{
		"键盘控制":     ModeKeyboard,
		"鼠标控制":     ModeMouse,
		"键鼠控制":     ModeBoth,
		"keyboard": ModeKeyboard,
		"mouse":    ModeMouse,
		"both":     ModeBoth,
	}
	for in, want := range cases {
		got, err := ParseControlMode(in)
		if err != nil || got != want {
			t.Fatalf("ParseControlMode(%q) = %q, %v；期望 %q", in, got, err, want)
		}
	}
	if _, err := ParseControlMode("乱写"); err == nil {
		t.Fatal("未知模式应该报错")
	}
}
