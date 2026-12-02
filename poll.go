package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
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
	needRefresh := a.ExpiresAt-time.Now().UnixMilli() < 5*60*1000
	s.mu.Unlock()

	if needRefresh {
		if err := s.refresh(id); err != nil {
			return
		}
	}
	code, body, hdr, err := s.fetchUsage(id)
	if err == nil && code == http.StatusUnauthorized {
		if s.refresh(id) != nil {
			return
		}
		code, body, hdr, err = s.fetchUsage(id)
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
		s.setErr(id, fmt.Sprintf("Limit okunamadı: HTTP %d %s", code, short(body)), false)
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
	s.mu.Unlock()
}

func (s *Store) fetchUsage(id string) (int, []byte, http.Header, error) {
	s.mu.Lock()
	a := s.find(id)
	if a == nil {
		s.mu.Unlock()
		return 0, nil, nil, errors.New("hesap silinmiş")
	}
	tok := a.AccessToken
	s.mu.Unlock()

	req, _ := http.NewRequest(http.MethodGet, usageURL, nil)
	req.Header.Set("Authorization", "Bearer "+tok)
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

// refresh: access token'ı yeniler, dönen yeni refresh token'ı hemen diske yazar.
func (s *Store) refresh(id string) error {
	s.mu.Lock()
	a := s.find(id)
	if a == nil {
		s.mu.Unlock()
		return errors.New("hesap silinmiş")
	}
	rt, scopes := a.RefreshToken, a.Scopes
	s.mu.Unlock()

	reqBody := map[string]string{
		"grant_type":    "refresh_token",
		"refresh_token": rt,
		"client_id":     clientID,
	}
	if len(scopes) > 0 {
		reqBody["scope"] = strings.Join(scopes, " ")
	}
	b, _ := json.Marshal(reqBody)
	req, _ := http.NewRequest(http.MethodPost, tokenURL, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		s.setErr(id, "Token yenileme bağlantı hatası: "+err.Error(), false)
		return err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		terminal := (resp.StatusCode == 400 || resp.StatusCode == 401 || resp.StatusCode == 403) &&
			strings.Contains(string(body), "invalid_grant")
		if terminal {
			s.setErr(id, "Bu hesabın oturumu kapanmış. Limitleri okumak için yeniden bağla.", true)
		} else {
			s.setErr(id, fmt.Sprintf("Token yenilenemedi: HTTP %d %s", resp.StatusCode, short(body)), false)
		}
		return fmt.Errorf("refresh HTTP %d", resp.StatusCode)
	}
	var r struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Scope        string `json:"scope"`
	}
	if err := json.Unmarshal(body, &r); err != nil || r.AccessToken == "" {
		s.setErr(id, "Token yenileme yanıtı anlaşılamadı", false)
		return errors.New("bad refresh response")
	}
	if r.ExpiresIn <= 0 {
		r.ExpiresIn = 3600
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a = s.find(id)
	if a == nil {
		return errors.New("hesap silinmiş")
	}
	a.AccessToken = r.AccessToken
	if r.RefreshToken != "" {
		a.RefreshToken = r.RefreshToken
	}
	a.ExpiresAt = time.Now().Add(time.Duration(r.ExpiresIn) * time.Second).UnixMilli()
	if r.Scope != "" {
		a.Scopes = strings.Fields(r.Scope)
	}
	if err := s.saveLocked(); err != nil {
		log.Printf("UYARI: yeni token diske yazılamadı (%s): %v", a.Name, err)
	}
	log.Printf("token yenilendi: %s", a.Name)
	return nil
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

func short(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		s = s[:200] + "…"
	}
	return s
}
