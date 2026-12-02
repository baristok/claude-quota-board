package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// ---------- veri ----------

// Account: panodaki bir Claude hesabı. Oturum bilgisi burada değil, hesabın kendi klasöründe
// (accountDir) resmi Claude Code'un yazdığı .credentials.json dosyasında durur.
type Account struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Email   string `json:"email,omitempty"`
	Plan    string `json:"plan,omitempty"`
	Tier    string `json:"tier,omitempty"`
	AddedAt int64  `json:"addedAt"`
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
	dataDir    string
	path       string
	accounts   []*Account
	status     map[string]*Status
	trigger    chan struct{}
	lastManual time.Time
	pending    map[string]*pendingLogin
	cliMu      sync.Mutex // aynı anda en fazla bir Claude Code işlemi (RAM için)
}

// pendingLogin: başlatılmış ama henüz kodu girilmemiş bir hesap bağlama işlemi.
// Arkada "claude auth login" çalışır ve yapıştırılacak kodu bekler.
type pendingLogin struct {
	id, name, accountID string
	dir                 string // girişin yazıldığı geçici klasör
	url                 string
	created             time.Time
	cmd                 *exec.Cmd
	stdin               io.WriteCloser
	out                 *syncBuf
	done                chan struct{}
	finishing           bool
}

func newStore(dir string) (*Store, error) {
	s := &Store{
		dataDir: dir,
		path:    filepath.Join(dir, "accounts.json"),
		status:  map[string]*Status{},
		trigger: make(chan struct{}, 1),
		pending: map[string]*pendingLogin{},
	}
	for _, d := range []string{"accounts", "home"} {
		if err := os.MkdirAll(filepath.Join(dir, d), 0o700); err != nil {
			return nil, err
		}
	}
	_ = os.RemoveAll(filepath.Join(dir, "pending")) // yarım kalmış girişler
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

func (s *Store) accountDir(id string) string { return filepath.Join(s.dataDir, "accounts", id) }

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

// loginInfo: başarılı girişten sonra Claude Code'dan okunan hesap bilgisi.
type loginInfo struct {
	Email, Plan, Tier string
}

// attachLocked: tamamlanan girişin klasörünü bir hesaba bağlar. Yeniden bağlamada ya da aynı
// e-postayla tekrar girişte mevcut hesabın oturumu değiştirilir, yeni hesap açılmaz.
func (s *Store) attachLocked(p *pendingLogin, info loginInfo) (*Account, error) {
	var a *Account
	if p.accountID != "" {
		a = s.find(p.accountID)
	}
	if a == nil && info.Email != "" {
		for _, x := range s.accounts {
			if strings.EqualFold(x.Email, info.Email) {
				a = x
			}
		}
	}
	isNew := a == nil
	if isNew {
		if len(s.accounts) >= maxAccounts {
			return nil, errors.New("en fazla 10 hesap eklenebilir")
		}
		name := p.name
		if name == "" {
			name = info.Email
		}
		if name == "" {
			name = fmt.Sprintf("Hesap %d", len(s.accounts)+1)
		}
		a = &Account{ID: newID(), Name: name, AddedAt: time.Now().UnixMilli()}
	} else if p.name != "" {
		a.Name = p.name
	}
	target := s.accountDir(a.ID)
	if err := os.RemoveAll(target); err != nil {
		return nil, err
	}
	if err := os.Rename(p.dir, target); err != nil {
		return nil, err
	}
	if isNew {
		s.accounts = append(s.accounts, a)
	}
	if info.Email != "" {
		a.Email = info.Email
	}
	if info.Plan != "" {
		a.Plan = info.Plan
	}
	if info.Tier != "" {
		a.Tier = info.Tier
	}
	delete(s.status, a.ID) // eski hata / needsLogin temizlensin
	if err := s.saveLocked(); err != nil {
		return nil, err
	}
	return a, nil
}

// syncBuf: arka plandaki işlemin çıktısını eşzamanlı okunabilir biçimde toplar.
type syncBuf struct {
	mu sync.Mutex
	b  []byte
}

func (b *syncBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.b) < 1<<20 {
		b.b = append(b.b, p...)
	}
	return len(p), nil
}

func (b *syncBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.b)
}
