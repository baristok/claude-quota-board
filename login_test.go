package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func TestParseCredentials(t *testing.T) {
	full := `{"claudeAiOauth":{"accessToken":"a","refreshToken":"r","expiresAt":1,"scopes":["user:inference","user:profile"],"subscriptionType":"max"}}`
	c, err := parseCredentials(full)
	if err != nil || c.RefreshToken != "r" || c.SubscriptionType != "max" {
		t.Fatalf("tam dosya: %v %+v", err, c)
	}
	if _, err := parseCredentials(`{"accessToken":"a","refreshToken":"r"}`); err != nil {
		t.Fatalf("iç nesne kabul edilmeli: %v", err)
	}
	if _, err := parseCredentials(`{"claudeAiOauth":{"accessToken":"a","refreshToken":"r","scopes":["user:inference"]}}`); err == nil {
		t.Fatal("user:profile olmayan token reddedilmeli")
	}
	if _, err := parseCredentials(`çöp`); err == nil {
		t.Fatal("bozuk JSON reddedilmeli")
	}
}

// Link ile giriş: start → URL'de PKCE challenge + state; finish "kod#state" ile token alır, hesabı ekler,
// aynı e-postayla tekrar giriş yeni hesap açmaz, mevcut hesabın token'larını yeniler.
func TestLoginFlow(t *testing.T) {
	var challenge string
	n := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			var b map[string]string
			_ = json.NewDecoder(r.Body).Decode(&b)
			sum := sha256.Sum256([]byte(b["code_verifier"]))
			if b["grant_type"] != "authorization_code" || b["code"] != "KOD" || b["redirect_uri"] != manualRedirect ||
				base64.RawURLEncoding.EncodeToString(sum[:]) != challenge {
				w.WriteHeader(400)
				w.Write([]byte(`{"error":"invalid_grant"}`))
				return
			}
			n++
			w.Write([]byte(`{"access_token":"A` + strconv.Itoa(n) + `","refresh_token":"R` + strconv.Itoa(n) + `","expires_in":28800,"scope":"user:profile user:inference","account":{"email_address":"ben@ornek.com"}}`))
		case "/profile":
			w.Write([]byte(`{"account":{"has_claude_max":true},"organization":{"organization_type":"claude_max","rate_limit_tier":"default_claude_max_20x"}}`))
		}
	}))
	defer srv.Close()
	tokenURL, profileURL = srv.URL+"/token", srv.URL+"/profile"

	s, _ := newStore(t.TempDir())
	login := func(name, code string) (int, map[string]string) {
		rec := httptest.NewRecorder()
		s.handleLoginStart(rec, httptest.NewRequest("POST", "/", strings.NewReader(`{"name":"`+name+`"}`)))
		var st map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		u, err := url.Parse(st["url"])
		if err != nil || u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("redirect_uri") != manualRedirect {
			t.Fatalf("authorize URL yanlış: %s", st["url"])
		}
		challenge = u.Query().Get("code_challenge")
		if code == "" {
			code = "KOD#" + u.Query().Get("state")
		}
		body, _ := json.Marshal(map[string]string{"loginId": st["loginId"], "code": code})
		rec = httptest.NewRecorder()
		s.handleLoginFinish(rec, httptest.NewRequest("POST", "/", strings.NewReader(string(body))))
		var out map[string]string
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	if code, out := login("İş", ""); code != 200 {
		t.Fatalf("giriş başarısız: %d %v", code, out)
	}
	if len(s.accounts) != 1 || s.accounts[0].Name != "İş" || s.accounts[0].Email != "ben@ornek.com" ||
		s.accounts[0].Plan != "max" || s.accounts[0].RefreshToken != "R1" {
		t.Fatalf("hesap yanlış kaydedildi: %+v", s.accounts[0])
	}
	if code, _ := login("", ""); code != 200 || len(s.accounts) != 1 || s.accounts[0].RefreshToken != "R2" || s.accounts[0].Name != "İş" {
		t.Fatalf("aynı e-posta yeni hesap açmamalı, token yenilenmeli: %+v", s.accounts)
	}
	if code, out := login("x", "KOD#baska-state"); code != 400 || !strings.Contains(out["error"], "başka bir giriş") {
		t.Fatalf("yanlış state reddedilmeli: %d %v", code, out)
	}
	if code, _ := login("x", "YANLIS"); code != 502 {
		t.Fatalf("geçersiz kod reddedilmeli: %d", code)
	}
}

func TestParseAuthCode(t *testing.T) {
	cases := map[string][2]string{
		"  abc#xyz \n": {"abc", "xyz"},
		"https://platform.claude.com/oauth/code/callback?code=abc&state=xyz": {"abc", "xyz"},
		"abc": {"abc", ""},
	}
	for in, want := range cases {
		if c, s := parseAuthCode(in); c != want[0] || s != want[1] {
			t.Errorf("%q → %q %q", in, c, s)
		}
	}
}
