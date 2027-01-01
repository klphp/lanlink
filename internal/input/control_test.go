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

// 旧对端（没有会话信令）：空闲规则要能撑住「用户点开始后先盯屏看几秒」。
// 浮窗打开后有 ControlWarmupAfter 暖机窗口（首次建 WebView2 要 1~3 秒），
// 暖机之后按 ControlIdleAfter 判空闲。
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

	// 暖机窗口内即便超过旧阈值 3 秒，也不该关（用户可能还没动鼠标）
	clk.Advance(5 * time.Second)
	if c.Tick() {
		t.Fatal("暖机窗口内不该结束控制")
	}
	if st := c.State(); !st.Active {
		t.Fatalf("暖机窗口内应保持 Active，得到 %+v", st)
	}

	// 暖机窗口过后，只要还在 ControlIdleAfter 内也保持
	clk.Advance(ControlWarmupAfter) // 累计 15 秒，其中活跃判定从暖机起点算
	if c.Tick() && !c.State().Active {
		// 这一拍刚好过了暖机窗口且距上次事件 > ControlIdleAfter 才会关，
		// 这里用 Allow 刷新一下事件继续验证「有事件就一直保持」。
		if err := c.Allow(); err != nil {
			t.Fatalf("刷新事件应放行，得到 %v", err)
		}
	}
	clk.Advance(2 * time.Second)
	if err := c.Allow(); err != nil {
		t.Fatalf("第二条事件应放行，得到 %v", err)
	}
	clk.Advance(ControlIdleAfter - time.Second)
	if c.Tick() {
		t.Fatal("距上次事件不足 ControlIdleAfter 不该结束")
	}
	if st := c.State(); !st.Active {
		t.Fatalf("未超过空闲阈值应保持 Active，得到 %+v", st)
	}

	// 再跨过阈值 → 结束控制并隐藏浮窗
	clk.Advance(2 * time.Second)
	if !c.Tick() {
		t.Fatal("超过 ControlIdleAfter 无新事件应结束控制")
	}
	if st := c.State(); st.Active || st.Stopped {
		t.Fatalf("控制结束后应 Active=false，得到 %+v", st)
	}
	got := rec.snapshot()
	if len(got) < 2 || got[0] != true || got[len(got)-1] != false {
		t.Fatalf("应回调 onShow(true) … onShow(false)，得到 %v", got)
	}

	// 结束后再 Tick 不重复回调
	before := len(rec.snapshot())
	if c.Tick() {
		t.Fatal("已结束状态 Tick 不应报告变化")
	}
	if len(rec.snapshot()) != before {
		t.Fatalf("重复 Tick 不该再回调，得到 %v", rec.snapshot())
	}
}

// 会话信令：session.start 开浮窗且保持 —— 假时钟推 30 秒（远超空闲阈值、
// 一条事件都没有）浮窗仍在；session.stop 才关。
func TestControlSessionKeepsOverlayWithoutEvents(t *testing.T) {
	c, clk, rec := newControlForTest()

	if !c.SessionStart() {
		t.Fatal("session.start 应打开浮窗")
	}
	if got := rec.snapshot(); len(got) != 1 || !got[0] {
		t.Fatalf("session.start 应回调 onShow(true)，得到 %v", got)
	}
	if !c.InSession() {
		t.Fatal("收到 session.start 后应处于会话中")
	}

	// 30 秒没有任何事件：浮窗必须一直开着（这是本轮修的那个 bug）
	for i := 0; i < 30; i++ {
		clk.Advance(time.Second)
		if c.Tick() {
			t.Fatalf("会话期间 Tick 不该结束控制（第 %d 秒）", i+1)
		}
	}
	if st := c.State(); !st.Active {
		t.Fatalf("30 秒无事件后浮窗仍应保持，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 1 {
		t.Fatalf("会话期间不该再回调 onShow，得到 %v", got)
	}

	// 重复 session.start 幂等：不再回调
	if c.SessionStart() {
		t.Fatal("已在会话中时重复 session.start 不应再回调")
	}
	if len(rec.snapshot()) != 1 {
		t.Fatalf("重复 session.start 不该再回调，得到 %v", rec.snapshot())
	}

	// session.stop → 关浮窗
	if !c.SessionStop() {
		t.Fatal("session.stop 应关掉浮窗")
	}
	if st := c.State(); st.Active {
		t.Fatalf("session.stop 后应 Active=false，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 2 || got[1] != false {
		t.Fatalf("session.stop 应回调 onShow(false)，得到 %v", got)
	}
	if c.InSession() {
		t.Fatal("session.stop 后不该还在会话中")
	}
	// 重复 session.stop 幂等
	if c.SessionStop() {
		t.Fatal("重复 session.stop 不应再回调")
	}
}

// 用户点「停止控制」→ 关浮窗且暂停；暂停 10 秒自动解除，**会话仍在**时
// 浮窗要重新打开（否则用户点掉按钮后再也回不来，控制方还在控制）。
func TestControlStopAutoResumeReopensWhenSessionAlive(t *testing.T) {
	c, clk, rec := newControlForTest()

	c.SessionStart()
	if !c.Stop() {
		t.Fatal("第一次 Stop 应返回 true")
	}
	if st := c.State(); st.Active || !st.Stopped {
		t.Fatalf("Stop 后应 Active=false/Stopped=true，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 2 || got[1] != false {
		t.Fatalf("Stop 应回调 onShow(false)，得到 %v", got)
	}
	if !c.InSession() {
		t.Fatal("用户点停止不该结束控制会话（控制方还在控制）")
	}

	// 9 秒：仍在暂停，浮窗不回来
	clk.Advance(9 * time.Second)
	if c.Tick() {
		t.Fatal("9 秒还没到自动解除时间")
	}
	if st := c.State(); !st.Stopped || st.Active {
		t.Fatalf("9 秒时应仍为暂停且浮窗关着，得到 %+v", st)
	}

	// 过 10 秒自动解除 + 会话仍在 → 浮窗重新打开
	clk.Advance(2 * time.Second)
	if !c.Tick() {
		t.Fatal("超过 10 秒 Tick 应自动解除暂停并重开浮窗")
	}
	if st := c.State(); st.Stopped || !st.Active {
		t.Fatalf("自动解除后应 Stopped=false/Active=true，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 3 || got[2] != true {
		t.Fatalf("会话仍在应回调 onShow(true) 重开浮窗，得到 %v", got)
	}

	// 之后仍然按会话保持：再推 30 秒不关
	for i := 0; i < 30; i++ {
		clk.Advance(time.Second)
		if c.Tick() {
			t.Fatalf("会话期间不该结束（第 %d 秒）", i+1)
		}
	}
	if !c.State().Active {
		t.Fatal("重开后的浮窗应继续按会话保持")
	}

	// 会话结束才关
	if !c.SessionStop() {
		t.Fatal("session.stop 应关掉浮窗")
	}
	if c.State().Active {
		t.Fatal("session.stop 后应 Active=false")
	}
}

// 暂停期间收到 session.start 不该把浮窗重新打开（那是用户刚点掉的意思）。
func TestControlSessionStartDuringStopDoesNotReopen(t *testing.T) {
	c, _, rec := newControlForTest()

	c.SessionStart()
	c.Stop()
	if c.SessionStart() {
		t.Fatal("暂停期间 session.start 不该重新打开浮窗")
	}
	if st := c.State(); st.Active || !st.Stopped {
		t.Fatalf("暂停期间应保持 Active=false/Stopped=true，得到 %+v", st)
	}
	if got := rec.snapshot(); len(got) != 2 {
		t.Fatalf("暂停期间不该再回调，得到 %v", got)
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
