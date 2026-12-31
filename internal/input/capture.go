package input

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// ControlMode 键鼠控制模式（托盘四种模式去掉「关闭」后的三种）。
type ControlMode string

const (
	// ModeKeyboard 只转发键盘。
	ModeKeyboard ControlMode = "keyboard"
	// ModeMouse 只转发鼠标。
	ModeMouse ControlMode = "mouse"
	// ModeBoth 键盘 + 鼠标。
	ModeBoth ControlMode = "both"
)

// ParseControlMode 把托盘文案（键盘控制 / 鼠标控制 / 键鼠控制）或英文取值翻成模式。
func ParseControlMode(s string) (ControlMode, error) {
	switch strings.TrimSpace(s) {
	case "keyboard", "键盘控制":
		return ModeKeyboard, nil
	case "mouse", "鼠标控制":
		return ModeMouse, nil
	case "both", "键鼠控制":
		return ModeBoth, nil
	}
	return "", fmt.Errorf("%w：不认识的键鼠控制模式 %q（可用 keyboard / mouse / both）", ErrInvalidArgument, s)
}

// maxKeyCode 采样键码范围（覆盖 macOS 0..127 与 Windows VK 0..255）。
const maxKeyCode = 256

// Sampler 平台输入采样接口（控制端本机）。
type Sampler interface {
	// Permission 本机能否读取全局输入（macOS 需要「辅助功能」授权；Windows 恒 true）。
	Permission() (bool, error)
	// Cursor 当前鼠标位置（屏幕像素）。
	Cursor() (x, y int)
	// Button 按键是否按下：btn 0 = 左键，1 = 右键。
	Button(btn int) bool
	// KeyState 某个键码是否按下。
	KeyState(code int) bool
	// KeyName 键码对应的 robotgo 键名；不认识的键返回 false（不转发）。
	KeyName(code int) (string, bool)
}

// minMoveGap 鼠标移动事件的最小间隔（每个事件一条通道请求，避免 50 次/秒地打通道）。
const minMoveGap = 30 * time.Millisecond

// Capture 控制端本机的键鼠采集：轮询 Sampler、边沿检测后产出 Event。
//
// 用轮询而不是系统钩子：钩子在两个平台都要消息循环 + 线程亲和（Windows 低层
// 钩子、macOS EventTap），而且 macOS 还要额外「输入监控」授权；轮询只要
// 「辅助功能」授权，与本项目已有的注入授权是同一个，未授权时能明确报错。
type Capture struct {
	smp  Sampler
	mode ControlMode
	poll time.Duration
	log  *slog.Logger
}

// NewCapture 构造采集器；smp 为 nil 用当前平台实现。
func NewCapture(smp Sampler, mode ControlMode, log *slog.Logger) *Capture {
	if smp == nil {
		smp = platformSampler()
	}
	if log == nil {
		log = slog.Default()
	}
	if mode == "" {
		mode = ModeBoth
	}
	return &Capture{smp: smp, mode: mode, poll: 20 * time.Millisecond, log: log}
}

// Permission 本机是否已授予读取全局输入的权限。
func (c *Capture) Permission() (bool, error) {
	if c == nil || c.smp == nil {
		return false, fmt.Errorf("%w：采集后端不可用", ErrUnsupported)
	}
	return c.smp.Permission()
}

// Run 阻塞采集直到 ctx 结束；每检出一条边沿就调 emit，emit 返回错误时退出。
//
// 启动那一刻已经按下的键、已经停着的光标位置不补发（先采一遍基线）。
func (c *Capture) Run(ctx context.Context, emit func(Event) error) error {
	if c == nil || c.smp == nil {
		return fmt.Errorf("%w：采集后端不可用", ErrUnsupported)
	}
	wantMouse := c.mode == ModeMouse || c.mode == ModeBoth
	wantKey := c.mode == ModeKeyboard || c.mode == ModeBoth

	lastX, lastY := c.smp.Cursor()
	var prevLeft, prevRight bool
	if wantMouse {
		prevLeft, prevRight = c.smp.Button(0), c.smp.Button(1)
	}
	prevDown := map[int]bool{}
	if wantKey {
		for code := 0; code < maxKeyCode; code++ {
			if _, ok := c.smp.KeyName(code); !ok {
				continue
			}
			if c.smp.KeyState(code) {
				prevDown[code] = true
			}
		}
	}
	var lastMove time.Time

	tk := time.NewTicker(c.poll)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tk.C:
		}
		if wantMouse {
			x, y := c.smp.Cursor()
			if x != lastX || y != lastY {
				lastX, lastY = x, y
				if lastMove.IsZero() || time.Since(lastMove) >= minMoveGap {
					lastMove = time.Now()
					if err := emit(Event{Type: EventMoveTo, X: x, Y: y}); err != nil {
						return err
					}
				}
			}
			if left := c.smp.Button(0); left != prevLeft {
				prevLeft = left
				typ := EventMouseUp
				if left {
					typ = EventMouseDown
				}
				if err := emit(Event{Type: typ}); err != nil {
					return err
				}
			}
			right := c.smp.Button(1)
			if right && !prevRight {
				if err := emit(Event{Type: EventRightClick}); err != nil {
					return err
				}
			}
			prevRight = right
		}
		if wantKey {
			for code := 0; code < maxKeyCode; code++ {
				name, ok := c.smp.KeyName(code)
				if !ok {
					continue
				}
				down := c.smp.KeyState(code)
				if down == prevDown[code] {
					continue
				}
				prevDown[code] = down
				typ := EventKeyUp
				if down {
					typ = EventKeyDown
				}
				if err := emit(Event{Type: typ, Key: name}); err != nil {
					return err
				}
			}
		}
	}
}
