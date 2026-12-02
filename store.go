package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------- veri ----------

type Account struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Email        string   `json:"email,omitempty"`
	AccessToken  string   `json:"accessToken"`
	RefreshToken string   `json:"refreshToken"`
	ExpiresAt    int64    `json:"expiresAt"` // epoch ms
	Scopes       []string `json:"scopes,omitempty"`
	Plan         string   `json:"plan,omitempty"`
	Tier         string   `json:"tier,omitempty"`
	AddedAt      int64    `json:"addedAt"`
}

type Window struct {
	Key         string  `json:"key"`
	Utilization float64 `json:"utilization"`
	ResetsAt    *string `json:"resetsAt"`
}

type Status struct {
	Windows    []Window        `json:"windows"`
	Raw        json.RawMessage `json:"raw,omitempty"`
	FetchedAt  int64           `json:"fetchedAt,omitempty"`
	Error      string          `json:"error,omitempty"`
	ErrorAt    int64           `json:"errorAt,omitempty"`
	NeedsLogin bool            `json:"needsLogin,omitempty"`
	retryAfter time.Time
}

type Store struct {
	mu         sync.Mutex
	path       string
	accounts   []*Account
	status     map[string]*Status
	trigger    chan struct{}
	lastManual time.Time
	pending    map[string]*pendingLogin
}

// pendingLogin: başlatılmış ama henüz kodu girilmemiş bir hesap bağlama işlemi.
type pendingLogin struct {
	verifier, state, name, accountID string
	created                          time.Time
}

func newStore(dir string) (*Store, error) {
	s := &Store{
		path:    filepath.Join(dir, "accounts.json"),
		status:  map[string]*Status{},
		trigger: make(chan struct{}, 1),
		pending: map[string]*pendingLogin{},
	}
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &s.accounts); err != nil {
		return nil, fmt.Errorf("%s okunamadı: %w", s.path, err)
	}
	return s, nil
}

// saveLocked: s.mu tutulurken çağrılır. Dosyayı atomik yazar (0600).
func (s *Store) saveLocked() error {
	b, err := json.MarshalIndent(s.accounts, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

func (s *Store) kick() {
	select {
	case s.trigger <- struct{}{}:
	default:
	}
}

func (s *Store) find(id string) *Account {
	for _, a := range s.accounts {
		if a.ID == id {
			return a
		}
	}
	return nil
}

func (s *Store) st(id string) *Status {
	st := s.status[id]
	if st == nil {
		st = &Status{}
		s.status[id] = st
	}
	return st
}

func (s *Store) setErr(id, msg string, needsLogin bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	st := s.st(id)
	st.Error, st.ErrorAt, st.NeedsLogin = msg, time.Now().UnixMilli(), needsLogin
}

func newID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func randB64(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

type tokenSet struct {
	AccessToken  string
	RefreshToken string
	ExpiresAt    int64
	Scopes       []string
	Email        string
	Plan, Tier   string
}

// upsertLocked: aynı e-postalı ya da verilen id'li hesap varsa token'larını yeniler, yoksa yeni hesap ekler.
func (s *Store) upsertLocked(accountID, name string, t tokenSet) (*Account, error) {
	var a *Account
	if accountID != "" {
		a = s.find(accountID)
	}
	if a == nil && t.Email != "" {
		for _, x := range s.accounts {
			if strings.EqualFold(x.Email, t.Email) {
				a = x
			}
		}
	}
	if a == nil {
		if len(s.accounts) >= maxAccounts {
			return nil, errors.New("en fazla 10 hesap eklenebilir")
		}
		if name == "" {
			name = t.Email
		}
		if name == "" {
			name = fmt.Sprintf("Hesap %d", len(s.accounts)+1)
		}
		a = &Account{ID: newID(), Name: name, AddedAt: time.Now().UnixMilli()}
		s.accounts = append(s.accounts, a)
	} else if name != "" {
		a.Name = name
	}
	a.AccessToken, a.RefreshToken, a.ExpiresAt = t.AccessToken, t.RefreshToken, t.ExpiresAt
	if len(t.Scopes) > 0 {
		a.Scopes = t.Scopes
	}
	if t.Email != "" {
		a.Email = t.Email
	}
	if t.Plan != "" {
		a.Plan = t.Plan
	}
	if t.Tier != "" {
		a.Tier = t.Tier
	}
	delete(s.status, a.ID) // eski hata / needsLogin temizlensin
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return a, nil
}
