//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// Giriş iptal edilince "script" ile birlikte altındaki claude da kapanmalı; yetim kalırsa
// klasöre yazmaya devam eder ve zombi süreç bırakır.
func TestKillGroupTakesChildren(t *testing.T) {
	cmd := exec.Command("sh", "-c", "sleep 60 & echo $!; wait")
	ownGroup(cmd, false)
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 32)
	n, _ := out.Read(buf)
	child, err := strconv.Atoi(strings.TrimSpace(string(buf[:n])))
	if err != nil {
		t.Fatalf("alt süreç numarası okunamadı: %q", buf[:n])
	}
	if err := killGroup(cmd); err != nil {
		t.Fatal(err)
	}
	_ = cmd.Wait()
	for i := 0; i < 50; i++ {
		if syscall.Kill(child, 0) != nil || isZombie(child) {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("alt süreç %d hâlâ çalışıyor", child)
}

func isZombie(pid int) bool {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	return err == nil && strings.Contains(string(b), ") Z ")
}
