package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ---------- hesap bağlama: resmi "claude auth login" ----------
//
// Pano Anthropic'in OAuth uçlarına kendisi gitmez. Claude Code'un giriş komutunu arka planda
// çalıştırır, verdiği linki kullanıcıya gösterir ve kullanıcının yapıştırdığı kodu ona iletir.
// Oturumu Claude Code hesabın klasörüne yazar; pano yalnızca okur.

const (
	loginTTL     = 15 * time.Minute
	maxPending   = 3
	linkTimeout  = 45 * time.Second
	finishTimout = 60 * time.Second
)

var authURLRe = regexp.MustCompile(`https://claude\.ai/oauth/authorize\?[^\s\x07\x1b"'<>]+`)

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func (s *Store) loginCmd(dir string) *exec.Cmd {
	var cmd *exec.Cmd
	if usePTY {
		cmd = exec.Command("script", "-qfec", shellQuote(claudeBin)+" auth login --claudeai", "/dev/null")
	} else {
		cmd = exec.Command(claudeBin, "auth", "login", "--claudeai")
	}
	// Geniş sanal terminal: link satıra bölünmesin.
	cmd.Env = append(s.claudeEnv(dir), "TERM=xterm-256color", "COLUMNS=500", "LINES=50")
	cmd.Dir = dir
	ownGroup(cmd, false)
	return cmd
}

func lastLine(out string) string {
	lines := strings.Split(strings.TrimSpace(out), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" && !strings.HasPrefix(l, "Paste code") {
			return short(l)
		}
	}
	return "Claude Code bir şey yazmadı"
}

func closed(ch chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// abort: bekleyen girişi sonlandırır ve geçici klasörünü siler.
func (s *Store) abort(p *pendingLogin) {
	s.mu.Lock()
	if s.pending[p.id] == p {
		delete(s.pending, p.id)
	}
	s.mu.Unlock()
	if p.cmd != nil && p.cmd.Process != nil && !closed(p.done) {
		_ = killGroup(p.cmd)
		<-p.done
	}
	_ = os.RemoveAll(p.dir)
}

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
	s.mu.Lock()
	if in.AccountID != "" && s.find(in.AccountID) == nil {
		s.mu.Unlock()
		writeErr(w, http.StatusNotFound, "Hesap bulunamadı.")
		return
	}
	if len(s.pending) >= maxPending {
		s.mu.Unlock()
		writeErr(w, http.StatusTooManyRequests, "Yarım kalmış çok fazla giriş var. Birkaç dakika sonra tekrar dene.")
		return
	}
	s.mu.Unlock()

	id := newID()
	p := &pendingLogin{
		id: id, name: in.Name, accountID: in.AccountID, created: time.Now(),
		dir: filepath.Join(s.dataDir, "pending", id), out: &syncBuf{}, done: make(chan struct{}),
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		writeErr(w, http.StatusInternalServerError, "Geçici klasör açılamadı: "+err.Error())
		return
	}
	p.cmd = s.loginCmd(p.dir)
	stdin, err := p.cmd.StdinPipe()
	if err == nil {
		p.stdin = stdin
		p.cmd.Stdout, p.cmd.Stderr = p.out, p.out
		err = p.cmd.Start()
	}
	if err != nil {
		_ = os.RemoveAll(p.dir)
		writeErr(w, http.StatusInternalServerError, "Claude Code başlatılamadı: "+err.Error())
		return
	}
	go func() { _ = p.cmd.Wait(); close(p.done) }()

	deadline := time.Now().Add(linkTimeout)
	for p.url == "" {
		if m := authURLRe.FindString(p.out.String()); m != "" {
			p.url = m
			break
		}
		if closed(p.done) || time.Now().After(deadline) {
			out := stripANSI([]byte(p.out.String()))
			s.abort(p)
			log.Printf("giriş linki alınamadı: %s", short(out))
			writeErr(w, http.StatusBadGateway, "Claude Code giriş linki vermedi: "+lastLine(out))
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	s.mu.Lock()
	s.pending[id] = p
	s.mu.Unlock()
	time.AfterFunc(loginTTL, func() {
		s.mu.Lock()
		still := s.pending[id] == p && !p.finishing
		s.mu.Unlock()
		if still {
			s.abort(p)
		}
	})
	writeJSON(w, http.StatusOK, map[string]string{"loginId": id, "url": p.url})
}

var codeRe = regexp.MustCompile(`^[A-Za-z0-9_\-#.~]{8,1000}$`)

func (s *Store) handleLoginFinish(w http.ResponseWriter, r *http.Request) {
	var in struct {
		LoginID string `json:"loginId"`
		Code    string `json:"code"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 8<<10)).Decode(&in); err != nil {
		writeErr(w, http.StatusBadRequest, "İstek okunamadı.")
		return
	}
	code := strings.TrimSpace(in.Code)
	if !codeRe.MatchString(code) {
		writeErr(w, http.StatusBadRequest, "Bu bir giriş kodu gibi görünmüyor. Girişten sonra çıkan kodun tamamını yapıştır.")
		return
	}
	s.mu.Lock()
	p := s.pending[in.LoginID]
	if p == nil || p.finishing {
		s.mu.Unlock()
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Bu giriş linkinin süresi doldu. Yeni link oluştur.", "restart": true})
		return
	}
	p.finishing = true
	s.mu.Unlock()

	mark := len(p.out.String())
	nl := "\r" // sanal terminalde Enter
	if !usePTY {
		nl = "\n"
	}
	_, _ = io.WriteString(p.stdin, code+nl)
	select {
	case <-p.done:
	case <-time.After(finishTimout):
	}
	out := stripANSI([]byte(p.out.String()[mark:]))

	info, err := s.loginResult(p)
	if err != nil {
		restart := closed(p.done)
		msg := "Giriş tamamlanamadı: " + lastLine(out) + "."
		if restart {
			s.abort(p)
			msg += " Yeni link oluşturup tekrar dene."
		} else {
			s.mu.Lock()
			p.finishing = false
			s.mu.Unlock()
		}
		log.Printf("giriş tamamlanamadı: %s", short(out))
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg, "restart": restart})
		return
	}

	s.mu.Lock()
	delete(s.pending, p.id)
	a, err := s.attachLocked(p, info)
	s.mu.Unlock()
	if err != nil {
		_ = os.RemoveAll(p.dir)
		writeErr(w, http.StatusInternalServerError, "Hesap kaydedilemedi: "+err.Error())
		return
	}
	log.Printf("hesap bağlandı: %s", a.Name)
	s.kick()
	writeJSON(w, http.StatusOK, map[string]string{"id": a.ID, "name": a.Name})
}

// loginResult: giriş işlemi başarıyla bittiyse oturumu ve hesap bilgisini döndürür.
func (s *Store) loginResult(p *pendingLogin) (loginInfo, error) {
	if !closed(p.done) || p.cmd.ProcessState == nil || !p.cmd.ProcessState.Success() {
		return loginInfo{}, errors.New("giriş bitmedi")
	}
	c, err := readCreds(p.dir)
	if err != nil {
		return loginInfo{}, err
	}
	info := loginInfo{Plan: c.SubscriptionType, Tier: c.RateLimitTier}

	s.cliMu.Lock()
	defer s.cliMu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, claudeBin, "auth", "status", "--json")
	cmd.Env, cmd.Dir = s.claudeEnv(p.dir), p.dir
	ownGroup(cmd, true)
	if out, err := cmd.Output(); err == nil {
		var st struct {
			Email            string `json:"email"`
			SubscriptionType string `json:"subscriptionType"`
		}
		if json.Unmarshal(out, &st) == nil {
			info.Email = st.Email
			if info.Plan == "" {
				info.Plan = st.SubscriptionType
			}
		}
	}
	return info, nil
}
