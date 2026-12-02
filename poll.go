package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---------- yoklama ----------

func (s *Store) loop(every time.Duration) {
	for {
		s.pollAll()
		select {
		case <-time.After(every):
		case <-s.trigger:
		}
	}
}

func (s *Store) pollAll() {
	s.mu.Lock()
	ids := make([]string, 0, len(s.accounts))
	for _, a := range s.accounts {
		ids = append(ids, a.ID)
	}
	s.mu.Unlock()
	for i, id := range ids {
		if i > 0 {
			time.Sleep(3 * time.Second) // hesaplar arasında boşluk: 429 riskini azaltır
		}
		s.pollOne(id)
	}
}

// creds: Claude Code'un hesabın klasörüne yazdığı oturumdan panonun ihtiyaç duyduğu kısım.
type creds struct {
	AccessToken      string `json:"accessToken"`
	ExpiresAt        int64  `json:"expiresAt"` // epoch ms
	SubscriptionType string `json:"subscriptionType"`
	RateLimitTier    string `json:"rateLimitTier"`
}

func readCreds(dir string) (creds, error) {
	var f struct {
		ClaudeAiOauth *creds `json:"claudeAiOauth"`
	}
	b, err := os.ReadFile(filepath.Join(dir, ".credentials.json"))
	if err != nil {
		return creds{}, err
	}
	if err := json.Unmarshal(b, &f); err != nil || f.ClaudeAiOauth == nil || f.ClaudeAiOauth.AccessToken == "" {
		return creds{}, errors.New("oturum dosyası anlaşılamadı")
	}
	return *f.ClaudeAiOauth, nil
}

// expiringSoon: Claude Code'un kendi yenileme payıyla uyumlu; bu süre kala yenileme istenir.
func (c creds) expiringSoon() bool { return c.ExpiresAt-time.Now().UnixMilli() < 5*60*1000 }

func (s *Store) pollOne(id string) {
	s.mu.Lock()
	a := s.find(id)
	if a == nil {
		s.mu.Unlock()
		return
	}
	st := s.st(id)
	if st.NeedsLogin || time.Now().Before(st.retryAfter) {
		s.mu.Unlock()
		return
	}
	dir := s.accountDir(id)
	s.mu.Unlock()

	c, err := readCreds(dir)
	if err != nil {
		s.setErr(id, "Bu hesabın oturumu bulunamadı.", true)
		return
	}
	if c.expiringSoon() {
		if c, err = s.renew(id, dir); err != nil {
			return
		}
	}
	code, body, hdr, err := fetchUsage(c.AccessToken)
	if err == nil && code == http.StatusUnauthorized {
		if c, err = s.renew(id, dir); err != nil {
			return
		}
		code, body, hdr, err = fetchUsage(c.AccessToken)
	}
	if err != nil {
		s.setErr(id, "Bağlantı hatası: "+err.Error(), false)
		return
	}
	switch {
	case code == http.StatusTooManyRequests:
		wait := parseRetryAfter(hdr.Get("Retry-After"))
		s.mu.Lock()
		s.st(id).retryAfter = time.Now().Add(wait)
		s.mu.Unlock()
		s.setErr(id, fmt.Sprintf("Anthropic hız sınırı (429), %s sonra tekrar denenecek", wait.Round(time.Second)), false)
		return
	case code != http.StatusOK:
		s.setErr(id, fmt.Sprintf("Limit okunamadı: HTTP %d %s", code, short(string(body))), false)
		return
	}
	wins, err := parseUsage(body)
	if err != nil {
		s.setErr(id, "Yanıt çözülemedi: "+err.Error(), false)
		return
	}
	s.mu.Lock()
	st = s.st(id)
	st.Windows, st.Raw, st.FetchedAt = wins, json.RawMessage(body), time.Now().UnixMilli()
	st.Error, st.ErrorAt = "", 0
	if a := s.find(id); a != nil && (c.SubscriptionType != "" && a.Plan != c.SubscriptionType || c.RateLimitTier != "" && a.Tier != c.RateLimitTier) {
		a.Plan, a.Tier = c.SubscriptionType, c.RateLimitTier
		_ = s.saveLocked()
	}
	s.mu.Unlock()
}

func fetchUsage(token string) (int, []byte, http.Header, error) {
	req, _ := http.NewRequest(http.MethodGet, usageURL, nil)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", betaHdr)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	return resp.StatusCode, b, resp.Header, err
}

// claudeEnv: Claude Code'u bir hesabın klasörüyle, panonun veri klasörü içinde çalıştırır.
func (s *Store) claudeEnv(dir string) []string {
	out := []string{}
	for _, e := range os.Environ() {
		if !strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") && !strings.HasPrefix(e, "HOME=") {
			out = append(out, e)
		}
	}
	return append(out,
		"CLAUDE_CONFIG_DIR="+dir,
		"HOME="+filepath.Join(s.dataDir, "home"),
		"DISABLE_AUTOUPDATER=1",
		"DISABLE_TELEMETRY=1",
		"DISABLE_ERROR_REPORTING=1",
		"NO_COLOR=1",
	)
}

var loggedOutRe = regexp.MustCompile(`(?i)(/login|not logged in|log in again|invalid_grant|oauth token (has )?(expired|revoked)|please run)`)

// renew: oturumu resmi Claude Code'a yeniletir. "claude -p /usage" model çalıştırmaz, kota harcamaz;
// geçerli oturuma ihtiyaç duyduğu için süresi dolmuş token'ı kendisi yeniler ve diske yazar.
func (s *Store) renew(id, dir string) (creds, error) {
	s.cliMu.Lock()
	defer s.cliMu.Unlock()
	before, _ := readCreds(dir)

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeBin, "-p", "/usage")
	cmd.Env, cmd.Dir = s.claudeEnv(dir), dir
	ownGroup(cmd, true)
	out, runErr := cmd.CombinedOutput()

	after, err := readCreds(dir)
	switch {
	case err == nil && after.ExpiresAt > time.Now().UnixMilli():
		if after.AccessToken != before.AccessToken {
			log.Printf("oturum yenilendi: %s", s.name(id))
		}
		return after, nil
	case loggedOutRe.Match(out):
		s.setErr(id, "Bu hesabın oturumu kapanmış.", true)
	case runErr != nil:
		s.setErr(id, "Oturum yenilenemedi: "+short(stripANSI(out)), false)
	default:
		s.setErr(id, "Oturum yenilenemedi, Claude Code token'ı güncellemedi.", false)
	}
	log.Printf("oturum yenilenemedi: %s: %v %s", s.name(id), runErr, short(stripANSI(out)))
	return creds{}, errors.New("yenilenemedi")
}

func (s *Store) name(id string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a := s.find(id); a != nil {
		return a.Name
	}
	return id
}

var windowOrder = map[string]int{
	"five_hour": 0, "seven_day": 1, "seven_day_opus": 2, "seven_day_sonnet": 3, "seven_day_oauth_apps": 4,
}

// parseUsage: yanıttaki {utilization, resets_at} içeren tüm five_hour / seven_day* pencerelerini toplar.
func parseUsage(body []byte) ([]Window, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(body, &m); err != nil {
		return nil, err
	}
	var out []Window
	for k, raw := range m {
		if !strings.HasPrefix(k, "five_hour") && !strings.HasPrefix(k, "seven_day") {
			continue
		}
		var w struct {
			Utilization *float64 `json:"utilization"`
			ResetsAt    *string  `json:"resets_at"`
		}
		if json.Unmarshal(raw, &w) != nil || w.Utilization == nil {
			continue
		}
		out = append(out, Window{Key: k, Utilization: *w.Utilization, ResetsAt: w.ResetsAt})
	}
	sort.Slice(out, func(i, j int) bool {
		oi, iok := windowOrder[out[i].Key]
		oj, jok := windowOrder[out[j].Key]
		if iok != jok {
			return iok
		}
		if iok && oi != oj {
			return oi < oj
		}
		return out[i].Key < out[j].Key
	})
	return out, nil
}

func parseRetryAfter(v string) time.Duration {
	d := 5 * time.Minute
	if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil && n > 0 {
		d = time.Duration(n) * time.Second
	} else if t, err := http.ParseTime(v); err == nil {
		d = time.Until(t)
	}
	if d < time.Minute {
		d = time.Minute
	}
	if d > time.Hour {
		d = time.Hour
	}
	return d
}

var ansiRe = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(\x07|\x1b\\)|\r`)

func stripANSI(b []byte) string { return ansiRe.ReplaceAllString(string(b), "") }

func short(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
