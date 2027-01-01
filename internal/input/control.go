package input

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// 受控态（本机收到远程 input.event 时）的时长口径。
const (
	// ControlIdleAfter 多久没有新事件算「控制结束」（浮窗自动隐藏）。
	//
	// 只在「没收到控制方会话信令」的旧对端路径上生效：那种情况只能靠事件
	// 推断控制是否还在。阈值放宽到 15 秒 —— 旧写法 3 秒时，用户点完「开始
	// 控制」还没动鼠标，浮窗（首次建 WebView2 要 1~3 秒）就被关了，屏幕上看
	// 不到「停止控制」按钮。
	ControlIdleAfter = 15 * time.Second
	// ControlWarmupAfter 浮窗打开后的暖机窗口：这段时间内不因空闲关闭
	// （窗口首次创建、页面还没渲染完时关掉，用户同样看不到按钮）。
	ControlWarmupAfter = 10 * time.Second
	// StopAutoResumeAfter 用户点了「停止控制」后，控制方多久没有新事件
	// 自动解除暂停（避免永久锁死，用户不需要手动恢复）。
	StopAutoResumeAfter = 10 * time.Second
	// controlTickInterval 状态机检查间隔。
	controlTickInterval = 200 * time.Millisecond
)

// ControlState 受控态的对外快照（绑定方法 InputControlState 返回它）。
type ControlState struct {
	// Active 正在被远程控制（浮窗显示中）。
	Active bool `json:"active"`
	// Stopped 用户已点「停止控制」，暂停接受注入（10 秒无事件自动解除）。
	Stopped bool `json:"stopped"`
}

// Control 受控态机：全部在内存里，不写 settings.json、不改用户的 opPermission。
//
// 三件事：
//   - 控制方发来 input.session.start / input.session.stop 时进入 / 退出一次
//     控制会话，会话期间浮窗一直开着（不看有没有鼠标事件）；
//   - 旧对端没有会话信令：退回「多久没有事件算结束」的空闲规则（阈值见
//     ControlIdleAfter，且浮窗打开后有 ControlWarmupAfter 暖机窗口）；
//   - 用户点「停止控制」进入暂停态：后续事件一律拒绝（ErrStopped）；
//     暂停态在控制方连续 10 秒没有新事件后自动解除，会话仍在则重新开浮窗。
type Control struct {
	mu     sync.Mutex
	log    *slog.Logger
	now    func() time.Time
	onShow func(active bool) // 受控开始 / 结束或用户停止时的回调（开关浮窗）

	active  bool
	stopped bool
	last    time.Time
	// session 收到控制方的会话开始信令且还没收到结束信令。
	session bool
	// openedAt 本轮浮窗打开的时间（暖机窗口的起点）。
	openedAt time.Time
}

// NewControl 构造受控态机。onShow 可为 nil（单测或没有浮窗时）。
func NewControl(log *slog.Logger, onShow func(active bool)) *Control {
	if log == nil {
		log = slog.Default()
	}
	return &Control{log: log, now: time.Now, onShow: onShow}
}

// SetNow 替换时钟（只给单测用）。
func (c *Control) SetNow(fn func() time.Time) {
	if c == nil || fn == nil {
		return
	}
	c.mu.Lock()
	c.now = fn
	c.mu.Unlock()
}

// InSession 当前是否处于控制方声明的控制会话里。
func (c *Control) InSession() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.session
}

// SessionStart 控制方发来会话开始信令：进入一次控制会话并保持浮窗。
//
// 用户刚点过「停止控制」（暂停态）时不重新开浮窗：那是用户的意思，
// 等暂停自动解除（会话仍在）再开。
func (c *Control) SessionStart() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	now := c.now()
	c.session = true
	opened := false
	if !c.active && !c.stopped {
		c.active = true
		c.openedAt = now
		opened = true
	}
	c.last = now
	cb := c.onShow
	c.mu.Unlock()

	if opened {
		c.log.Info("远程控制开始（收到会话开始信令）")
		if cb != nil {
			cb(true)
		}
	}
	return opened
}

// SessionStop 控制方发来会话结束信令：结束会话并关浮窗。返回是否确实关掉了浮窗。
func (c *Control) SessionStop() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	wasActive := c.active
	c.session = false
	c.active = false
	c.stopped = false
	cb := c.onShow
	c.mu.Unlock()

	if wasActive {
		c.log.Info("远程控制结束（收到会话结束信令）")
		if cb != nil {
			cb(false)
		}
	}
	return wasActive
}

// Allow 在注入一批事件之前调用：决定这次事件是否允许注入。
//
//   - 暂停态且距上次事件不足 10 秒 → ErrStopped；
//   - 暂停态已过 10 秒 → 自动解除暂停并继续（会话仍在则重开浮窗）；
//   - 允许 → 刷新 last，若是新一轮控制则开浮窗。
func (c *Control) Allow() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	now := c.now()
	reopened := false
	if c.stopped {
		if now.Sub(c.last) >= StopAutoResumeAfter {
			c.stopped = false
			c.log.Info("远程控制暂停已自动解除（控制方 10 秒无新事件）")
			if c.session && !c.active {
				reopened = true
			}
		} else {
			c.mu.Unlock()
			return ErrStopped
		}
	}
	started := false
	if !c.active {
		c.active = true
		c.openedAt = now
		started = true
	}
	c.last = now
	cb := c.onShow
	c.mu.Unlock()

	if started {
		c.log.Info("远程控制开始（本机正在接受远程键鼠注入）")
		if cb != nil {
			cb(true)
		}
	} else if reopened {
		c.log.Info("控制会话仍在，重新显示停止控制浮窗")
		if cb != nil {
			cb(true)
		}
	}
	return nil
}

// Stop 用户点了「停止控制」：进入暂停态并关掉浮窗。返回是否确实进入了暂停态。
func (c *Control) Stop() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	already := c.stopped
	wasActive := c.active
	c.stopped = true
	c.active = false
	cb := c.onShow
	// 暂停从「停的这一刻」起算：不刷新 last 的话下一次事件会立刻
	// 触发自动解除，按钮等于没点。
	c.last = c.now()
	c.mu.Unlock()

	if !already {
		c.log.Info("用户已停止接受远程控制（暂停 10 秒，收到新事件后自动解除）")
	}
	if wasActive && cb != nil {
		cb(false)
	}
	return !already
}

// Tick 按当前时间推进状态机。run 循环与单测都调它。返回状态是否变化。
func (c *Control) Tick() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	now := c.now()
	changed := false
	ended := false
	reopened := false
	// 空闲规则只在没有会话信令时生效（旧对端）；有会话时浮窗一直保持。
	if c.active && !c.session &&
		now.Sub(c.openedAt) >= ControlWarmupAfter &&
		now.Sub(c.last) >= ControlIdleAfter {
		c.active = false
		ended = true
		changed = true
	}
	if c.stopped && now.Sub(c.last) >= StopAutoResumeAfter {
		c.stopped = false
		changed = true
		c.log.Info("远程控制暂停已自动解除（控制方 10 秒无新事件）")
		if c.session && !c.active {
			c.active = true
			c.openedAt = now
			reopened = true
		}
	}
	cb := c.onShow
	c.mu.Unlock()

	if ended {
		c.log.Info("远程控制结束（15 秒无新事件）")
		if cb != nil {
			cb(false)
		}
	}
	if reopened {
		c.log.Info("控制会话仍在，重新显示停止控制浮窗")
		if cb != nil {
			cb(true)
		}
	}
	return changed
}

// Run 起一个 ticker 持续推进状态机，ctx 取消即退出。
func (c *Control) Run(ctx context.Context) {
	if c == nil {
		return
	}
	t := time.NewTicker(controlTickInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			c.Tick()
		}
	}
}

// State 当前状态快照。
func (c *Control) State() ControlState {
	if c == nil {
		return ControlState{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return ControlState{Active: c.active, Stopped: c.stopped}
}
