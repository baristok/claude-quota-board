package main

import (
	"os/exec"
	"time"
)

// Windows yalnız geliştirme içindir; süreç grubu yok, doğrudan süreç sonlandırılır.
func ownGroup(cmd *exec.Cmd, _ bool) { cmd.WaitDelay = 5 * time.Second }

func killGroup(cmd *exec.Cmd) error {
	if cmd.Process == nil {
		return nil
	}
	return cmd.Process.Kill()
}
