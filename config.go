package main

import (
	"net/http"
	"os"
	"time"
)

// Testlerde sahte sunucuya yönlendirmek için var.
var (
	usageURL     = "https://api.anthropic.com/api/oauth/usage"
	profileURL   = "https://api.anthropic.com/api/oauth/profile"
	tokenURL     = "https://platform.claude.com/v1/oauth/token"
	authorizeURL = "https://claude.com/cai/oauth/authorize"
	// Giriş sonrası Anthropic'in kodu gösterdiği sayfa (sunucuya yönlendirmeye izin verilmiyor).
	manualRedirect = "https://platform.claude.com/oauth/code/callback"
	oauthScopes    = "org:create_api_key user:profile user:inference user:sessions:claude_code user:mcp_servers user:file_upload"
)

const (
	clientID = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"
	betaHdr  = "oauth-2025-04-20"

	maxAccounts = 10
)

var (
	userAgent  = env("CLAUDE_UA", "claude-code/2.1.331")
	httpClient = &http.Client{Timeout: 15 * time.Second}
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
