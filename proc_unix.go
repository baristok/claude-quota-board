//go:build !windows

package main

import (
	"os/exec"
	"syscall"
	"time"
)

// ownGroup: süreci kendi süreç grubunda başlatır; sonlandırılınca yalnız kendisi değil,
// başlattığı alt süreçler de (ör. "script" altındaki claude) birlikte kapanır.
// CommandContext ile oluşturulduysa zaman aşımı da tüm grubu kapatır.
func ownGroup(cmd *exec.Cmd, withCtx bool) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if withCtx {
		cmd.Cancel = func() error { return killGroup(cmd) }
	}
	cmd.WaitDelay = 5 * time.Second
}

func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
