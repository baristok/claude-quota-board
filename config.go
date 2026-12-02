package main

import (
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Testlerde sahte sunucuya / sahte claude'a yönlendirmek için var.
var (
	usageURL = "https://api.anthropic.com/api/oauth/usage"
	// claudeBin: resmi Claude Code CLI. Giriş ve oturum yenileme tamamen ona bırakılır.
	claudeBin = env("CLAUDE_BIN", "claude")
	// usePTY: "claude auth login" etkileşimli bir terminal bekler; "script" ile sanal terminal açılır.
	usePTY = env("CLAUDE_LOGIN_PTY", "1") == "1"
)

const (
	betaHdr     = "oauth-2025-04-20"
	maxAccounts = 10
)

var (
	userAgent  = os.Getenv("CLAUDE_UA") // boşsa açılışta kurulu Claude Code sürümünden alınır
	httpClient = &http.Client{Timeout: 15 * time.Second}
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

// claudeVersion: "2.1.334 (Claude Code)" çıktısından sürüm numarasını döndürür.
func claudeVersion() string {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, claudeBin, "--version").Output()
	if err != nil {
		return ""
	}
	if f := strings.Fields(string(out)); len(f) > 0 {
		return f[0]
	}
	return ""
}
