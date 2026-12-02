package main

import (
	"encoding/json"
	"io"
	"log"
	"net/http"
	"os"
	"strings"
	"time"
)

// ---------- HTTP ----------

type accountView struct {
	ID     string  `json:"id"`
	Name   string  `json:"name"`
	Email  string  `json:"email,omitempty"`
	Plan   string  `json:"plan,omitempty"`
	Tier   string  `json:"tier,omitempty"`
	Status *Status `json:"status"`
}

func (s *Store) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	out := struct {
		Now         int64         `json:"now"`
		PollMinutes int           `json:"pollMinutes"`
		Accounts    []accountView `json:"accounts"`
	}{Now: time.Now().UnixMilli(), PollMinutes: pollMinutes, Accounts: []accountView{}}
	for _, a := range s.accounts {
		cp := *s.st(a.ID)
		out.Accounts = append(out.Accounts, accountView{ID: a.ID, Name: a.Name, Email: a.Email, Plan: a.Plan, Tier: a.Tier, Status: &cp})
	}
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, out)
}

func (s *Store) handleRename(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	_ = json.NewDecoder(io.LimitReader(r.Body, 4<<10)).Decode(&in)
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" || len([]rune(in.Name)) > 40 {
		writeErr(w, http.StatusBadRequest, "Hesap adı 1-40 karakter olmalı.")
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.find(r.PathValue("id"))
	if a == nil {
		writeErr(w, http.StatusNotFound, "Hesap bulunamadı.")
		return
	}
	a.Name = in.Name
	if err := s.saveLocked(); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Store) handleDelete(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, a := range s.accounts {
		if a.ID == id {
			s.accounts = append(s.accounts[:i], s.accounts[i+1:]...)
			delete(s.status, id)
			if err := s.saveLocked(); err != nil {
				writeErr(w, http.StatusInternalServerError, err.Error())
				return
			}
			_ = os.RemoveAll(s.accountDir(id)) // oturum dosyası da gitsin
			log.Printf("hesap silindi: %s", a.Name)
			writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
			return
		}
	}
	writeErr(w, http.StatusNotFound, "hesap yok")
}

func (s *Store) handleRefresh(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if time.Since(s.lastManual) < time.Minute {
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "dakikada en fazla 1 elle yenileme")
		return
	}
	s.lastManual = time.Now()
	s.mu.Unlock()
	s.kick()
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// JSON dışı POST/DELETE'leri reddeder (CSRF'e karşı basit koruma: tarayıcı başka siteden
// application/json gövdesini ön kontrol olmadan gönderemez).
func requireJSON(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			writeErr(w, http.StatusUnsupportedMediaType, "Content-Type application/json olmalı")
			return
		}
		next(w, r)
	}
}
