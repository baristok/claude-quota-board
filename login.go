package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ---------- hesap ekleme ----------

type credFields struct {
	AccessToken      string   `json:"accessToken"`
	RefreshToken     string   `json:"refreshToken"`
	ExpiresAt        int64    `json:"expiresAt"`
	Scopes           []string `json:"scopes"`
	SubscriptionType string   `json:"subscriptionType"`
	RateLimitTier    string   `json:"rateLimitTier"`
}

// parseCredentials: .credentials.json içeriğinin tamamını ya da sadece claudeAiOauth nesnesini kabul eder.
func parseCredentials(text string) (*credFields, error) {
	var wrap struct {
		ClaudeAiOauth *credFields `json:"claudeAiOauth"`
	}
	if err := json.Unmarshal([]byte(text), &wrap); err != nil {
		return nil, errors.New("geçerli bir JSON değil")
	}
	c := wrap.ClaudeAiOauth
	if c == nil {
		c = &credFields{}
		_ = json.Unmarshal([]byte(text), c)
	}
	if c.RefreshToken == "" || c.AccessToken == "" {
		return nil, errors.New("accessToken / refreshToken bulunamadı (claudeAiOauth)")
	}
	if len(c.Scopes) > 0 {
		ok := false
		for _, sc := range c.Scopes {
			if sc == "user:profile" {
				ok = true
			}
		}
		if !ok {
			return nil, errors.New("bu token'da user:profile yetkisi yok (setup-token ile alınmış olabilir); /login ile giriş yap")
		}
	}
	return c, nil
}

// ---------- link ile giriş (OAuth + PKCE) ----------

func (s *Store) handleLoginStart(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name      string `json:"name"`
		AccountID string `json:"accountId"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in)
	in.Name = strings.TrimSpace(in.Name)
	if len([]rune(in.Name)) > 40 {
		writeErr(w, http.StatusBadRequest, "Hesap adı en fazla 40 karakter olabilir.")
		return
	}
	p := &pendingLogin{verifier: randB64(32), state: randB64(32), name: in.Name, accountID: in.AccountID, created: time.Now()}
	sum := sha256.Sum256([]byte(p.verifier))
	q := url.Values{}
	q.Set("code", "true")
	q.Set("client_id", clientID)
	q.Set("response_type", "code")
	q.Set("redirect_uri", manualRedirect)
	q.Set("scope", oauthScopes)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	q.Set("state", p.state)

	id := newID()
	s.mu.Lock()
	for k, v := range s.pending {
		if time.Since(v.created) > 15*time.Minute {
			delete(s.pending, k)
		}
	}
	if len(s.pending) >= 20 {
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "Çok fazla yarım kalmış giriş var. 15 dakika sonra tekrar dene.")
		return
	}
	s.pending[id] = p
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"loginId": id, "url": authorizeURL + "?" + q.Encode()})
}

// parseAuthCode: "kod#state", tam callback URL'si ya da yalnız kod kabul eder.
func parseAuthCode(in string) (code, state string) {
	in = strings.TrimSpace(in)
	if strings.HasPrefix(in, "http") {
		if u, err := url.Parse(in); err == nil {
			code, state = u.Query().Get("code"), u.Query().Get("state")
			if code == "" && u.Fragment != "" {
				code = u.Fragment
			}
			return
		}
	}
	if i := strings.Index(in, "#"); i >= 0 {
		return in[:i], in[i+1:]
	}
	return in, ""
}

func (s *Store) handleLoginFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LoginID string `json:"loginId"`
		Code    string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "İstek okunamadı.")
		return
	}
	s.mu.Lock()
	p := s.pending[in.LoginID]
	s.mu.Unlock()
	if p == nil || time.Since(p.created) > 15*time.Minute {
		writeErr(w, http.StatusBadRequest, "Bu giriş linkinin süresi doldu. Yeni link oluştur.")
		return
	}
	code, state := parseAuthCode(in.Code)
	if code == "" {
		writeErr(w, http.StatusBadRequest, "Kod boş. Giriş sonrası çıkan kodun tamamını yapıştır.")
		return
	}
	if state != "" && state != p.state {
		writeErr(w, http.StatusBadRequest, "Bu kod başka bir giriş linkine ait. Son açtığın linkin kodunu yapıştır.")
		return
	}
	t, err := exchangeCode(code, p)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err.Error())
		return
	}
	fillProfile(&t)

	s.mu.Lock()
	delete(s.pending, in.LoginID)
	a, err := s.upsertLocked(p.accountID, p.name, t)
	s.mu.Unlock()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "Hesap kaydedilemedi: "+err.Error())
		return
	}
	log.Printf("hesap bağlandı: %s", a.Name)
	s.kick()
	writeJSON(w, http.StatusOK, map[string]string{"id": a.ID, "name": a.Name})
}

func exchangeCode(code string, p *pendingLogin) (tokenSet, error) {
	body, _ := json.Marshal(map[string]string{
		"grant_type":    "authorization_code",
		"code":          code,
		"redirect_uri":  manualRedirect,
		"client_id":     clientID,
		"code_verifier": p.verifier,
		"state":         p.state,
	})
	req, _ := http.NewRequest(http.MethodPost, tokenURL, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return tokenSet{}, errors.New("Anthropic'e bağlanılamadı: " + err.Error())
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		if strings.Contains(string(b), "invalid_grant") {
			return tokenSet{}, errors.New("Kod geçersiz ya da daha önce kullanılmış. Yeni link oluşturup tekrar dene.")
		}
		return tokenSet{}, fmt.Errorf("Giriş tamamlanamadı: HTTP %d %s", resp.StatusCode, short(b))
	}
	var r struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
		Account      struct {
			EmailAddress string `json:"email_address"`
		} `json:"account"`
	}
	if json.Unmarshal(b, &r) != nil || r.AccessToken == "" || r.RefreshToken == "" {
		return tokenSet{}, errors.New("Anthropic'in yanıtı anlaşılamadı.")
	}
	if r.ExpiresIn <= 0 {
		r.ExpiresIn = 3600
	}
	return tokenSet{
		AccessToken: r.AccessToken, RefreshToken: r.RefreshToken,
		ExpiresAt: time.Now().Add(time.Duration(r.ExpiresIn) * time.Second).UnixMilli(),
		Scopes:    strings.Fields(r.Scope), Email: r.Account.EmailAddress,
	}, nil
}

// fillProfile: e-posta ve plan bilgisini almaya çalışır; başarısız olursa sessizce geçer.
func fillProfile(t *tokenSet) {
	req, _ := http.NewRequest(http.MethodGet, profileURL, nil)
	req.Header.Set("Authorization", "Bearer "+t.AccessToken)
	req.Header.Set("anthropic-beta", betaHdr)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}
	var p struct {
		Account struct {
			Email        string `json:"email"`
			EmailAddress string `json:"email_address"`
			HasMax       bool   `json:"has_claude_max"`
			HasPro       bool   `json:"has_claude_pro"`
		} `json:"account"`
		Organization struct {
			Type string `json:"organization_type"`
			Tier string `json:"rate_limit_tier"`
		} `json:"organization"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&p) != nil {
		return
	}
	if t.Email == "" {
		t.Email = p.Account.EmailAddress
	}
	if t.Email == "" {
		t.Email = p.Account.Email
	}
	switch {
	case p.Account.HasMax || strings.Contains(p.Organization.Type, "max"):
		t.Plan = "max"
	case p.Account.HasPro || strings.Contains(p.Organization.Type, "pro"):
		t.Plan = "pro"
	case strings.Contains(p.Organization.Type, "team"):
		t.Plan = "team"
	case strings.Contains(p.Organization.Type, "enterprise"):
		t.Plan = "enterprise"
	}
	t.Tier = p.Organization.Tier
}

func (s *Store) handleAdd(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        string `json:"name"`
		Credentials string `json:"credentials"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "istek okunamadı")
		return
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		writeErr(w, http.StatusBadRequest, "hesap adı 1-40 karakter olmalı")
		return
	}
	c, err := parseCredentials(in.Credentials)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	t := tokenSet{
		AccessToken: c.AccessToken, RefreshToken: c.RefreshToken, ExpiresAt: c.ExpiresAt,
		Scopes: c.Scopes, Plan: c.SubscriptionType, Tier: c.RateLimitTier,
	}
	fillProfile(&t)
	s.mu.Lock()
	defer s.mu.Unlock()
	a, err := s.upsertLocked("", in.Name, t)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	log.Printf("hesap eklendi: %s", a.Name)
	s.kick()
	writeJSON(w, http.StatusOK, map[string]string{"id": a.ID})
}
