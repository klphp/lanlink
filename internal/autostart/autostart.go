// Package autostart 管理「开机自启动」的系统注册。
//
// 各平台做法：
//   - macOS：写 ~/Library/LaunchAgents/com.klphp.lanlink.plist（RunAtLoad，指向当前可执行文件），
//     再用 launchctl bootstrap 载入；卸载走 launchctl bootout 并删掉 plist。
//   - Windows：写 HKCU\Software\Microsoft\Windows\CurrentVersion\Run 的 LanLink 值。
//   - 其它平台：返回 ErrUnsupported。
//
// 路径一律用 os.UserHomeDir() 拼，不写死任何本机绝对路径。
package autostart

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// 错误码：err.<域>.<名字>，上层按前缀识别。
var (
	// ErrUnsupported 当前平台不支持开机自启动注册。
	ErrUnsupported = errors.New("err.autostart.unsupported")
	// ErrEnableFailed 注册开机自启动失败。
	ErrEnableFailed = errors.New("err.autostart.enableFailed")
	// ErrDisableFailed 取消开机自启动失败。
	ErrDisableFailed = errors.New("err.autostart.disableFailed")
	// ErrStatusFailed 读不到开机自启动状态（区别于「已关闭」）。
	ErrStatusFailed = errors.New("err.autostart.statusFailed")
)

// Runner 执行系统命令（launchctl 等）。测试注入假实现，避免真动用户的登录项。
type Runner interface {
	Run(name string, args ...string) error
}

type execRunner struct{}

func (execRunner) Run(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		if msg := strings.TrimSpace(string(out)); msg != "" {
			return fmt.Errorf("%s %s 失败：%w：%s", name, strings.Join(args, " "), err, msg)
		}
		return fmt.Errorf("%s %s 失败：%w", name, strings.Join(args, " "), err)
	}
	return nil
}

// Options 构造 Manager 的可注入项；零值即用运行环境（测试只改 Home / Exe / UID / Run）。
type Options struct {
	GOOS string
	Home string
	Exe  string
	UID  int
	Run  Runner
}

// Manager 一份开机自启动注册的句柄。
type Manager struct {
	goos string
	home string
	exe  string
	uid  int
	run  Runner
}

// New 按运行环境（或 Options 里的覆盖值）构造 Manager。
func New(o Options) *Manager {
	m := &Manager{goos: o.GOOS, home: o.Home, exe: o.Exe, uid: o.UID, run: o.Run}
	if m.goos == "" {
		m.goos = runtime.GOOS
	}
	if m.home == "" {
		if h, err := os.UserHomeDir(); err == nil {
			m.home = h
		}
	}
	if m.exe == "" {
		if e, err := os.Executable(); err == nil {
			m.exe = e
		}
	}
	if m.uid == 0 {
		m.uid = os.Getuid()
	}
	if m.run == nil {
		m.run = execRunner{}
	}
	return m
}

// 包级快捷入口：用当前运行环境注册 / 卸载 / 查状态。
func Enable() error         { return New(Options{}).Enable() }
func Disable() error        { return New(Options{}).Disable() }
func Status() (bool, error) { return New(Options{}).Status() }

// Enable 注册开机自启动。失败时错误里带 ErrEnableFailed 与具体原因。
func (m *Manager) Enable() error {
	if err := platformEnable(m); err != nil {
		if errors.Is(err, ErrUnsupported) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrEnableFailed, err)
	}
	return nil
}

// Disable 取消开机自启动。失败时错误里带 ErrDisableFailed 与具体原因。
func (m *Manager) Disable() error {
	if err := platformDisable(m); err != nil {
		if errors.Is(err, ErrUnsupported) {
			return err
		}
		return fmt.Errorf("%w: %w", ErrDisableFailed, err)
	}
	return nil
}

// Status 只读判断是否已注册：未注册返回 (false, nil)；
// 读不到（权限、IO 错误）返回 error，绝不谎报 false 当成功。
func (m *Manager) Status() (bool, error) {
	on, err := platformStatus(m)
	if err != nil {
		if errors.Is(err, ErrUnsupported) {
			return false, err
		}
		return false, fmt.Errorf("%w: %w", ErrStatusFailed, err)
	}
	return on, nil
}
