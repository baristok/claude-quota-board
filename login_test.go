package main

import (
	"encoding/json"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func post(t *testing.T, h func(w *httptest.ResponseRecorder, body string), body string) (int, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h(rec, body)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

func (s *Store) testStart(t *testing.T, body string) (int, map[string]any) {
	return post(t, func(w *httptest.ResponseRecorder, b string) {
		s.handleLoginStart(w, httptest.NewRequest("POST", "/", strings.NewReader(b)))
	}, body)
}

func (s *Store) testFinish(t *testing.T, id, code string) (int, map[string]any) {
	b, _ := json.Marshal(map[string]string{"loginId": id, "code": code})
	return post(t, func(w *httptest.ResponseRecorder, b string) {
		s.handleLoginFinish(w, httptest.NewRequest("POST", "/", strings.NewReader(b)))
	}, string(b))
}

// Claude Code'un verdiği link kullanıcıya iletilir, yapıştırılan kod ona gönderilir, oturum
// hesabın klasörüne taşınır. Aynı e-postayla tekrar giriş yeni hesap açmaz.
func TestLoginFlowViaClaudeCode(t *testing.T) {
	useFakeClaude(t)
	s, _ := newStore(t.TempDir())

	code, st := s.testStart(t, `{"name":"İş"}`)
	if code != 200 || st["url"] != "https://claude.ai/oauth/authorize?z-TEST123" {
		t.Fatalf("link alınamadı: %d %v", code, st)
	}
	code, out := s.testFinish(t, st["loginId"].(string), "GECERLI-KOD#durum")
	if code != 200 {
		t.Fatalf("giriş başarısız: %d %v", code, out)
	}
	if len(s.accounts) != 1 {
		t.Fatalf("hesap eklenmedi: %+v", s.accounts)
	}
	a := s.accounts[0]
	if a.Name != "İş" || a.Email != "ben@ornek.com" || a.Plan != "max" || a.Tier != "default_claude_max_20x" {
		t.Fatalf("hesap bilgisi yanlış: %+v", a)
	}
	if c, err := readCreds(s.accountDir(a.ID)); err != nil || c.AccessToken != "A1" {
		t.Fatalf("oturum hesabın klasörüne taşınmadı: %v %+v", err, c)
	}
	if left, _ := os.ReadDir(s.dataDir + "/pending"); len(left) != 0 {
		t.Fatalf("geçici klasör kaldı: %v", left)
	}

	_, st = s.testStart(t, `{}`)
	if code, out := s.testFinish(t, st["loginId"].(string), "GECERLI-KOD#durum"); code != 200 || len(s.accounts) != 1 || s.accounts[0].Name != "İş" {
		t.Fatalf("aynı e-posta yeni hesap açmamalı: %d %v %+v", code, out, s.accounts)
	}
}

func TestLoginWrongCode(t *testing.T) {
	useFakeClaude(t)
	s, _ := newStore(t.TempDir())
	_, st := s.testStart(t, `{}`)
	id := st["loginId"].(string)
	code, out := s.testFinish(t, id, "YANLIS-KOD#durum")
	if code != 400 || out["restart"] != true || !strings.Contains(out["error"].(string), "Invalid code") {
		t.Fatalf("yanlış kod reddedilmeli ve yeniden başlatma istenmeli: %d %v", code, out)
	}
	if len(s.accounts) != 0 || len(s.pending) != 0 {
		t.Fatalf("yanlış koddan sonra iz kalmamalı: %+v %+v", s.accounts, s.pending)
	}
	if code, out := s.testFinish(t, id, "GECERLI-KOD#durum"); code != 400 || out["restart"] != true {
		t.Fatalf("biten giriş tekrar kullanılamamalı: %d %v", code, out)
	}
}

func TestLoginRejectsJunkCode(t *testing.T) {
	useFakeClaude(t)
	s, _ := newStore(t.TempDir())
	_, st := s.testStart(t, `{}`)
	defer s.abort(s.pending[st["loginId"].(string)])
	for _, bad := range []string{"", "kısa", "boşluklu kod 12345678", "kod\n/exit\n12345"} {
		if code, _ := s.testFinish(t, st["loginId"].(string), bad); code != 400 {
			t.Errorf("%q reddedilmeliydi", bad)
		}
	}
	if s.pending[st["loginId"].(string)] == nil {
		t.Fatal("geçersiz biçimli kod bekleyen girişi bozmamalı")
	}
}

func TestLoginReconnectKeepsAccount(t *testing.T) {
	useFakeClaude(t)
	s, _ := newStore(t.TempDir())
	s.accounts = []*Account{{ID: "eski", Name: "Yedek", Email: "baska@ornek.com"}}
	_, st := s.testStart(t, `{"accountId":"eski"}`)
	if code, out := s.testFinish(t, st["loginId"].(string), "GECERLI-KOD#durum"); code != 200 {
		t.Fatalf("yeniden bağlama başarısız: %d %v", code, out)
	}
	if len(s.accounts) != 1 || s.accounts[0].ID != "eski" || s.accounts[0].Name != "Yedek" {
		t.Fatalf("yeniden bağlama aynı hesabı güncellemeli: %+v", s.accounts)
	}
	if _, err := readCreds(s.accountDir("eski")); err != nil {
		t.Fatalf("oturum mevcut hesabın klasörüne yazılmadı: %v", err)
	}
}
