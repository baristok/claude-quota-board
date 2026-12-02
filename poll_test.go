package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// useFakeClaude: testleri gerçek CLI yerine testdata/fake-claude.sh ile çalıştırır.
func useFakeClaude(t *testing.T) {
	t.Helper()
	p, err := filepath.Abs("testdata/fake-claude.sh")
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(p, 0o755)
	oldBin, oldPTY := claudeBin, usePTY
	claudeBin, usePTY = p, false
	t.Cleanup(func() { claudeBin, usePTY = oldBin, oldPTY })
}

// writeCreds: bir hesabın klasörüne Claude Code biçiminde oturum dosyası yazar.
func writeCreds(t *testing.T, dir, token string, expiresAt time.Time) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	b := `{"claudeAiOauth":{"accessToken":"` + token + `","refreshToken":"R","expiresAt":` +
		strconv.FormatInt(expiresAt.UnixMilli(), 10) + `,"subscriptionType":"pro"}}`
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(b), 0o600); err != nil {
		t.Fatal(err)
	}
}

func usageServer(t *testing.T, wantToken string, calls *int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		if r.Header.Get("Authorization") != "Bearer "+wantToken || r.Header.Get("anthropic-beta") != betaHdr {
			w.WriteHeader(401)
			return
		}
		w.Write([]byte(`{"five_hour":{"utilization":50,"resets_at":"2026-12-02T18:00:00Z"},"seven_day":{"utilization":20,"resets_at":"2026-12-06T09:00:00Z"}}`))
	}))
	t.Cleanup(srv.Close)
	old := usageURL
	usageURL = srv.URL
	t.Cleanup(func() { usageURL = old })
}

func TestParseUsage(t *testing.T) {
	body := `{"five_hour":{"utilization":37.0,"resets_at":"2026-12-02T18:00:00Z"},
	"seven_day":{"utilization":12.5,"resets_at":"2026-12-06T09:00:00Z"},
	"seven_day_opus":null,"seven_day_sonnet":{"utilization":4,"resets_at":null},
	"extra_usage":{"is_enabled":false,"utilization":null}}`
	w, err := parseUsage([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	if len(w) != 3 || w[0].Key != "five_hour" || w[1].Key != "seven_day" || w[2].Key != "seven_day_sonnet" {
		t.Fatalf("beklenmeyen pencereler: %+v", w)
	}
	if w[0].Utilization != 37 || w[2].ResetsAt != nil {
		t.Fatalf("değerler yanlış: %+v", w)
	}
}

// Geçerli oturum: Claude Code hiç çalıştırılmadan limitler okunur, plan bilgisi güncellenir.
func TestPollValidToken(t *testing.T) {
	useFakeClaude(t)
	calls := 0
	usageServer(t, "A1", &calls)
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "x", Name: "H1"}}
	writeCreds(t, s.accountDir("x"), "A1", time.Now().Add(time.Hour))
	s.pollOne("x")
	st := s.status["x"]
	if st.Error != "" || len(st.Windows) != 2 || st.Windows[0].Utilization != 50 || calls != 1 {
		t.Fatalf("durum yanlış: %+v calls=%d", st, calls)
	}
	if s.accounts[0].Plan != "pro" {
		t.Fatalf("plan güncellenmedi: %+v", s.accounts[0])
	}
}

// Süresi dolmak üzere: oturumu Claude Code ("-p /usage") yeniler, pano yeni token'la okur.
func TestPollRenewsViaClaudeCode(t *testing.T) {
	useFakeClaude(t)
	calls := 0
	usageServer(t, "A2", &calls)
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "x", Name: "H1"}}
	writeCreds(t, s.accountDir("x"), "A1", time.Now().Add(time.Minute))
	s.pollOne("x")
	st := s.status["x"]
	if st.Error != "" || len(st.Windows) != 2 || calls != 1 {
		t.Fatalf("yenileme sonrası okunmadı: %+v calls=%d", st, calls)
	}
	c, _ := readCreds(s.accountDir("x"))
	if c.AccessToken != "A2" {
		t.Fatalf("Claude Code token'ı yenilemedi: %+v", c)
	}
}

// Anthropic 401 dönerse bir kez Claude Code ile yenilenip tekrar denenir.
func TestPoll401RenewsOnce(t *testing.T) {
	useFakeClaude(t)
	calls := 0
	usageServer(t, "A2", &calls)
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "x", Name: "H1"}}
	writeCreds(t, s.accountDir("x"), "IPTAL", time.Now().Add(time.Hour))
	s.pollOne("x")
	if st := s.status["x"]; st.Error != "" || calls != 2 {
		t.Fatalf("401 sonrası yenilenip tekrar denenmeliydi: %+v calls=%d", st, calls)
	}
}

// Oturum kapanmışsa hesap "yeniden bağla" durumuna geçer ve bir daha yoklanmaz.
func TestLoggedOutStopsPolling(t *testing.T) {
	useFakeClaude(t)
	t.Setenv("FAKE_LOGGED_OUT", "1")
	calls := 0
	usageServer(t, "A2", &calls)
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "x", Name: "H1"}}
	writeCreds(t, s.accountDir("x"), "A1", time.Now().Add(-time.Hour))
	s.pollOne("x")
	s.pollOne("x")
	if st := s.status["x"]; !st.NeedsLogin || calls != 0 {
		t.Fatalf("oturum kapalıyken durmalıydı: %+v calls=%d", st, calls)
	}
}

// Oturum dosyası yoksa (ör. eski sürümden kalan hesap) yeniden bağlama istenir.
func TestMissingSessionNeedsLogin(t *testing.T) {
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "x", Name: "H1"}}
	s.pollOne("x")
	if !s.status["x"].NeedsLogin {
		t.Fatalf("oturumsuz hesap yeniden bağlama istemeli: %+v", s.status["x"])
	}
}
