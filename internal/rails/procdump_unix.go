//go:build !windows

package rails

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

// processGroupAttr 让子进程成为独立进程组（rail 关闭时整组清理）。
func processGroupAttr() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{Setpgid: true}
}

// killProcessGroup 终止进程组（尽力而为）。
func killProcessGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
	time.Sleep(300 * time.Millisecond)
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}

var _ = os.Interrupt
