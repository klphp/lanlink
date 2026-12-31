package input

import (
	"errors"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"
)

// quietLogger 单测用：不往 stdout 刷日志（状态机每次都会打 info）。
func quietLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// fakeClock 可注入时钟，不靠 sleep 真等。
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// recorder 记录 onShow 回调（false = 隐藏浮窗、true = 显示）。
type recorder struct {
	mu    sync.Mutex
	calls []bool
}

func (r *recorder) onShow(active bool) {
	r.mu.Lock()
	r.calls = append(r.calls, active)
	r.mu.Unlock()
}

func (r *recorder) snapshot() []bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]bool, len(r.calls))
	copy(out, r.calls)
	return out
}

func newControlForTest() (*Control, *fakeClock, *recorder) {
	clk := newFakeClock()
	rec := &recorder{}
	c := NewControl(quietLogger(), rec.onShow)
	c.SetNow(clk.Now)
	return c, clk, rec
}

// 受控开始：第一条事件开浮窗，之后 2.9 秒内还有事件就一直保持。
func TestControlActiveUntilIdle(t *testing.T) {
	c, clk, rec := newControlForTest()

	if err := c.Allow(); err != nil {
		t.Fatalf("首条事件应放行，得到 %v", err)
	}
	if st := c.State(); !st.Active || st.Stopped {
		t.Fatalf("首条事件后应 Active=true/Stopped=false，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 1 || !got[0] {
		t.Fatalf("受控开始应回调一次 onShow(true)，得到 %v", got)
	}

	// 事件持续刷新：2 秒、4 秒（跨过 3 秒，但中间有事件）都在控制中
	clk.Advance(2 * time.Second)
	if err := c.Allow(); err != nil {
		t.Fatalf("第二条事件应放行，得到 %v", err)
	}
	clk.Advance(2 * time.Second)
	if c.Tick() {
		t.Fatal("距上次事件 2 秒（<3s）不该结束")
	}
	if st := c.State(); !st.Active {
		t.Fatalf("2 秒不该结束控制，得到 %+v", st)
	}

	// 再等 1.5 秒 → 共 3.5 秒没有新事件，Tick 应结束控制并隐藏浮窗
	clk.Advance(1500 * time.Millisecond)
	if !c.Tick() {
		t.Fatal("3 秒无新事件应结束控制")
	}
	if st := c.State(); st.Active || st.Stopped {
		t.Fatalf("控制结束后应 Active=false，得到 %+v", st)
	}
	got := rec.snapshot()
	if len(got) != 2 || got[0] != true || got[1] != false {
		t.Fatalf("应回调 onShow(true) → onShow(false)，得到 %v", got)
	}

	// 结束后再 Tick 不重复回调
	if c.Tick() {
		t.Fatal("已结束状态 Tick 不应报告变化")
	}
	if len(rec.snapshot()) != 2 {
		t.Fatalf("重复 Tick 不该再回调，得到 %v", rec.snapshot())
	}
}

// 点「停止控制」→ 暂停态：10 秒内的事件一律 ErrStopped（errors.Is 为真）。
func TestControlStopRejectsUntilAutoResume(t *testing.T) {
	c, clk, rec := newControlForTest()

	if err := c.Allow(); err != nil {
		t.Fatal(err)
	}
	if !c.Stop() {
		t.Fatal("第一次 Stop 应返回 true（确实进入了暂停态）")
	}
	st := c.State()
	if st.Active || !st.Stopped {
		t.Fatalf("停止后应 Active=false/Stopped=true，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 2 || got[1] != false {
		t.Fatalf("Stop 应回调 onShow(false) 隐藏浮窗，得到 %v", got)
	}

	// 暂停期内的 10 秒：每次都要被拒，errors.Is 认这个错
	// （累计 0 / 2 / 7 秒，都还没到 10 秒的自动解除点）
	for _, adv := range []time.Duration{0, 2 * time.Second, 5 * time.Second} {
		clk.Advance(adv)
		err := c.Allow()
		if err == nil {
			t.Fatal("暂停期内的注入必须被拒绝，不能静默成功")
		}
		if !errors.Is(err, ErrStopped) {
			t.Fatalf("应返回 ErrStopped，得到 %v", err)
		}
	}

	// 已过 10 秒 → 自动解除暂停，下一次事件放行（并且不再开浮窗：控制方早已停手）
	clk.Advance(3 * time.Second) // 累计 10 秒
	if err := c.Allow(); err != nil {
		t.Fatalf("10 秒无新事件后暂停应自动解除，得到 %v", err)
	}
	if st := c.State(); st.Stopped {
		t.Fatalf("自动解除后 Stopped 应为 false，得到 %+v", st)
	}
	if !c.State().Active {
		t.Fatal("自动解除后的这条事件应重新开始受控（Active=true）")
	}

	// 重复 Stop 幂等：第二次返回 false，不重复打日志
	if !c.Stop() {
		t.Fatal("第二次 Stop 前处于 active 但未 stopped，应返回 true")
	}
	if c.Stop() {
		t.Fatal("已暂停时再 Stop 应返回 false")
	}
}

// Tick 也要能自动解除暂停（控制方彻底不来了，浮窗已关、ticker 继续跑）。
func TestControlStopAutoResumeByTick(t *testing.T) {
	c, clk, rec := newControlForTest()

	if err := c.Allow(); err != nil {
		t.Fatal(err)
	}
	c.Stop()

	clk.Advance(9 * time.Second)
	if c.Tick() {
		t.Fatal("9 秒还没到自动解除时间")
	}
	if !c.State().Stopped {
		t.Fatal("9 秒时仍应处于暂停态")
	}

	clk.Advance(2 * time.Second) // 累计 11 秒
	if !c.Tick() {
		t.Fatal("超过 10 秒 Tick 应自动解除暂停")
	}
	if c.State().Stopped {
		t.Fatal("自动解除后 Stopped 应为 false")
	}
	// 自动解除不开浮窗：控制方已经 10 秒没来，浮窗不该又蹦出来
	if got := rec.snapshot(); len(got) != 2 {
		t.Fatalf("自动解除不应触发 onShow，得到 %v", got)
	}
}

// nil Control 一律放行（Options.Control 没给时不能把功能挡死）。
func TestNilControlAllows(t *testing.T) {
	var c *Control
	if err := c.Allow(); err != nil {
		t.Fatalf("nil Control 应放行，得到 %v", err)
	}
	if c.Tick() {
		t.Fatal("nil Control Tick 应返回 false")
	}
	if c.Stop() {
		t.Fatal("nil Control Stop 应返回 false")
	}
	if st := c.State(); st.Active || st.Stopped {
		t.Fatalf("nil Control 状态应为零值，得到 %+v", st)
	}
	c.Run(t.Context()) // nil 也不能 panic
}

// 服务层的 allowRemote 走的是 Control：暂停时 Inject 路径要返回 ErrStopped。
func TestServiceAllowRemoteUsesControl(t *testing.T) {
	c, _, _ := newControlForTest()
	svc := New(Options{Backend: &fakeBackend{}, Logger: quietLogger(), Control: c})

	if err := svc.allowRemote(); err != nil {
		t.Fatalf("首条远程事件应放行，得到 %v", err)
	}
	c.Stop()
	if err := svc.allowRemote(); !errors.Is(err, ErrStopped) {
		t.Fatalf("暂停后 allowRemote 应返回 ErrStopped，得到 %v", err)
	}

	// 没给 Control 的 Service 永远放行
	plain := New(Options{Backend: &fakeBackend{}, Logger: quietLogger()})
	if err := plain.allowRemote(); err != nil {
		t.Fatalf("无 Control 的 Service 应放行，得到 %v", err)
	}
}

// 受控态是内存态：Stop 不改任何持久化设置（这里只确认没有副作用到 State 之外）。
func TestControlStateIsMemoryOnly(t *testing.T) {
	c, clk, _ := newControlForTest()
	_ = c.Allow()
	c.Stop()
	if st := c.State(); !st.Stopped {
		t.Fatalf("应为暂停态，得到 %+v", st)
	}
	clk.Advance(StopAutoResumeAfter)
	c.Tick()
	if st := c.State(); st.Stopped || st.Active {
		t.Fatalf("自动解除后应回到空闲态，得到 %+v", st)
	}
}
