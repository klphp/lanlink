//go:build windows

package mcp

import (
	"fmt"
	"os"
	"os/exec"
)

// setProcessGroup Windows 不做进程组设置（killProcessGroup 用 taskkill /T 终止进程树）。
func setProcessGroup(_ *exec.Cmd) {}

// killProcessGroup 终止进程树：优先 taskkill /F /T（连同子进程），失败再退回直接 Kill。
func killProcessGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	if err := exec.Command("taskkill", "/F", "/T", "/PID", fmt.Sprint(pid)).Run(); err == nil {
		return nil
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}
