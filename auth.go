package main

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"
)

// ---------- Cloudflare Access JWT doğrulama ----------

type cfAccess struct {
	team, aud string
	mu        sync.Mutex
	keys      map[string]*rsa.PublicKey
	fetched   time.Time
}

func (c *cfAccess) key(kid string) (*rsa.PublicKey, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if k, ok := c.keys[kid]; ok && time.Since(c.fetched) < 6*time.Hour {
		return k, nil
	}
	if time.Since(c.fetched) < 30*time.Second && c.keys != nil {
		return nil, errors.New("bilinmeyen anahtar")
	}
	resp, err := httpClient.Get("https://" + c.team + "/cdn-cgi/access/certs")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var set struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&set); err != nil {
		return nil, err
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "RSA" {
			continue
		}
		n, err1 := base64.RawURLEncoding.DecodeString(k.N)
		e, err2 := base64.RawURLEncoding.DecodeString(k.E)
		if err1 != nil || err2 != nil {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	}
	c.keys, c.fetched = keys, time.Now()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, errors.New("bilinmeyen anahtar")
}

func (c *cfAccess) verify(tok string, now time.Time, keyFn func(string) (*rsa.PublicKey, error)) error {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return errors.New("bozuk token")
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	hb, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || json.Unmarshal(hb, &hdr) != nil || hdr.Alg != "RS256" {
		return errors.New("desteklenmeyen başlık")
	}
	key, err := keyFn(hdr.Kid)
	if err != nil {
		return err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return errors.New("bozuk imza")
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, sum[:], sig); err != nil {
		return errors.New("imza geçersiz")
	}
	pb, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return errors.New("bozuk içerik")
	}
	var cl struct {
		Aud json.RawMessage `json:"aud"`
		Iss string          `json:"iss"`
		Exp int64           `json:"exp"`
		Nbf int64           `json:"nbf"`
	}
	if err := json.Unmarshal(pb, &cl); err != nil {
		return errors.New("bozuk içerik")
	}
	if cl.Iss != "https://"+c.team {
		return errors.New("yanlış iss")
	}
	if cl.Exp == 0 || now.Unix() > cl.Exp+60 || (cl.Nbf != 0 && now.Unix() < cl.Nbf-60) {
		return errors.New("süresi dolmuş")
	}
	var auds []string
	if json.Unmarshal(cl.Aud, &auds) != nil {
		var one string
		if json.Unmarshal(cl.Aud, &one) != nil {
			return errors.New("bozuk aud")
		}
		auds = []string{one}
	}
	for _, a := range auds {
		if a == c.aud {
			return nil
		}
	}
	return errors.New("yanlış aud")
}

func (c *cfAccess) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tok := r.Header.Get("Cf-Access-Jwt-Assertion")
		if tok == "" {
			if ck, err := r.Cookie("CF_Authorization"); err == nil {
				tok = ck.Value
			}
		}
		if tok == "" {
			http.Error(w, "Cloudflare Access girişi gerekli", http.StatusUnauthorized)
			return
		}
		if err := c.verify(tok, time.Now(), c.key); err != nil {
			http.Error(w, "Cloudflare Access doğrulanamadı: "+err.Error(), http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// basicAuth: Cloudflare Access kullanmayanlar için tek kullanıcılı şifre koruması.
func basicAuth(user, pass string, next http.Handler) http.Handler {
	wantU, wantP := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(pass))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		gotU, gotP := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
		if !ok || subtle.ConstantTimeCompare(gotU[:], wantU[:]) != 1 || subtle.ConstantTimeCompare(gotP[:], wantP[:]) != 1 {
			w.Header().Set("WWW-Authenticate", `Basic realm="claude-quota-board", charset="UTF-8"`)
			http.Error(w, "Giriş gerekli", http.StatusUnauthorized)
			return
		}
		next.ServeHTTP(w, r)
	})
}
