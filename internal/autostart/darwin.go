package autostart

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
)

// launchAgentLabel 登录项标识，同时也是 plist 的文件名主体。
const launchAgentLabel = "com.klphp.lanlink"

// plistPath ~/Library/LaunchAgents/com.klphp.lanlink.plist（用 Home 拼，不写死绝对路径）。
func (m *Manager) plistPath() string {
	return filepath.Join(m.home, "Library", "LaunchAgents", launchAgentLabel+".plist")
}

// plistBody 生成 LaunchAgent plist：登录时由 RunAtLoad 拉起，程序指向当前可执行文件。
func plistBody(exe string) ([]byte, error) {
	var esc bytes.Buffer
	if err := xml.EscapeText(&esc, []byte(exe)); err != nil {
		return nil, fmt.Errorf("转义可执行文件路径失败：%w", err)
	}
	body := `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + launchAgentLabel + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc.String() + `</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
</dict>
</plist>
`
	return []byte(body), nil
}

// launchDomain 当前用户的 launchd 域（gui/<uid>）。
func (m *Manager) launchDomain() string {
	return "gui/" + strconv.Itoa(m.uid)
}

func (m *Manager) enableDarwin() error {
	if m.home == "" {
		return fmt.Errorf("拿不到用户主目录，无法写 LaunchAgents")
	}
	if m.exe == "" {
		return fmt.Errorf("拿不到当前可执行文件路径，无法写 LaunchAgent 的 ProgramArguments")
	}
	body, err := plistBody(m.exe)
	if err != nil {
		return err
	}
	p := m.plistPath()
	dir := filepath.Dir(p)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("建目录 %s 失败：%w", dir, err)
	}
	// 原子写：同目录临时文件写完再 rename，别让 launchd 读到半个 plist。
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, body, 0o644); err != nil {
		return fmt.Errorf("写 %s 失败：%w", tmp, err)
	}
	if err := os.Rename(tmp, p); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("写 %s 失败：%w", p, err)
	}
	// 已经载入过的话 bootstrap 会报 already loaded —— 先 bootout 一次把它卸掉。
	// 这一步失败很正常（本来就是没载入的状态），所以不看它的返回值；
	// 真正决定「开机是否自动拉起」的是 plist 文件本身。
	_ = m.run.Run("launchctl", "bootout", m.launchDomain()+"/"+launchAgentLabel)
	if err := m.run.Run("launchctl", "bootstrap", m.launchDomain(), p); err != nil {
		return fmt.Errorf("launchctl bootstrap 失败：%w", err)
	}
	return nil
}

func (m *Manager) disableDarwin() error {
	if m.home == "" {
		return fmt.Errorf("拿不到用户主目录，无法定位 LaunchAgents")
	}
	p := m.plistPath()
	_, statErr := os.Stat(p)
	existed := statErr == nil
	if statErr != nil && !os.IsNotExist(statErr) {
		return fmt.Errorf("读 %s 失败：%w", p, statErr)
	}
	// bootout 在「本来就没载入」时也会报错，所以只在 plist 本来存在时才把它的错误往上报；
	// plist 删掉后下次登录就不会再拉起，这是 Status 认的准。
	if err := m.run.Run("launchctl", "bootout", m.launchDomain()+"/"+launchAgentLabel); err != nil && existed {
		return fmt.Errorf("launchctl bootout 失败：%w", err)
	}
	if existed {
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return fmt.Errorf("删 %s 失败：%w", p, err)
		}
	}
	return nil
}

// statusDarwin 只看 plist 在不在；读不到（权限、ENOTDIR 等）返回 error，不谎报 false。
func (m *Manager) statusDarwin() (bool, error) {
	if m.home == "" {
		return false, fmt.Errorf("拿不到用户主目录，无法定位 LaunchAgents")
	}
	p := m.plistPath()
	_, err := os.Stat(p)
	if err == nil {
		return true, nil
	}
	if os.IsNotExist(err) {
		return false, nil
	}
	return false, fmt.Errorf("读 %s 失败：%w", p, err)
}
