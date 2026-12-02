package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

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

// Uçtan uca: süresi dolmuş token → yenile (refresh token döner, diske yazılır) → limitleri oku.
func TestPollRefreshesAndRotates(t *testing.T) {
	var gotRefresh map[string]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			_ = json.NewDecoder(r.Body).Decode(&gotRefresh)
			w.Write([]byte(`{"access_token":"A2","refresh_token":"R2","expires_in":28800,"scope":"user:inference user:profile"}`))
		case "/usage":
			if r.Header.Get("Authorization") != "Bearer A2" || r.Header.Get("anthropic-beta") != betaHdr {
				w.WriteHeader(401)
				return
			}
			w.Write([]byte(`{"five_hour":{"utilization":50,"resets_at":"2026-12-02T18:00:00Z"},"seven_day":{"utilization":20,"resets_at":"2026-12-06T09:00:00Z"}}`))
		}
	}))
	defer srv.Close()
	usageURL, tokenURL = srv.URL+"/usage", srv.URL+"/token"

	dir := t.TempDir()
	s, _ := newStore(dir)
	s.accounts = []*Account{{ID: "x", Name: "H1", AccessToken: "A1", RefreshToken: "R1", ExpiresAt: 0, Scopes: []string{"user:profile"}}}
	s.pollOne("x")

	if gotRefresh["refresh_token"] != "R1" || gotRefresh["client_id"] != clientID || gotRefresh["grant_type"] != "refresh_token" {
		t.Fatalf("yenileme isteği yanlış: %v", gotRefresh)
	}
	st := s.status["x"]
	if st.Error != "" || len(st.Windows) != 2 || st.Windows[0].Utilization != 50 {
		t.Fatalf("durum yanlış: %+v", st)
	}
	b, _ := os.ReadFile(dir + "/accounts.json")
	if !strings.Contains(string(b), `"R2"`) || strings.Contains(string(b), `"R1"`) {
		t.Fatalf("yeni refresh token diske yazılmadı: %s", b)
	}
}

func TestInvalidGrantStopsPolling(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(400)
		w.Write([]byte(`{"error":"invalid_grant"}`))
	}))
	defer srv.Close()
	usageURL, tokenURL = srv.URL+"/usage", srv.URL+"/token"
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "x", Name: "H1", AccessToken: "A1", RefreshToken: "R1"}}
	s.pollOne("x")
	s.pollOne("x")
	if !s.status["x"].NeedsLogin || calls != 1 {
		t.Fatalf("invalid_grant sonrası durmalıydı: needsLogin=%v calls=%d", s.status["x"].NeedsLogin, calls)
	}
}
