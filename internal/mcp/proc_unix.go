//go:build !windows

package mcp

import (
	"os/exec"
	"syscall"
)

// setProcessGroup 让子进程自成进程组，这样 job.kill 能连同它拉起的孙进程一起终止
// （否则 `/bin/sh -c "sleep 30"` 被杀掉 sh 后 sleep 仍占着输出管道，Wait 会等满 30 秒）。
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// killProcessGroup 终止整个进程组（pid 为该组组长的 pid）。
func killProcessGroup(pid int) error {
	if pid <= 0 {
		return nil
	}
	return syscall.Kill(-pid, syscall.SIGKILL)
}
