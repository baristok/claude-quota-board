package main

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func signJWT(t *testing.T, k *rsa.PrivateKey, claims map[string]any) string {
	h := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","kid":"k1"}`))
	cb, _ := json.Marshal(claims)
	p := base64.RawURLEncoding.EncodeToString(cb)
	sum := sha256.Sum256([]byte(h + "." + p))
	sig, err := rsa.SignPKCS1v15(rand.Reader, k, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return h + "." + p + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestCFAccessVerify(t *testing.T) {
	k, _ := rsa.GenerateKey(rand.Reader, 2048)
	other, _ := rsa.GenerateKey(rand.Reader, 2048)
	c := &cfAccess{team: "x.cloudflareaccess.com", aud: "AUD1"}
	keyFn := func(string) (*rsa.PublicKey, error) { return &k.PublicKey, nil }
	now := time.Now()
	good := map[string]any{"aud": []string{"AUD1"}, "iss": "https://x.cloudflareaccess.com", "exp": now.Add(time.Hour).Unix()}
	if err := c.verify(signJWT(t, k, good), now, keyFn); err != nil {
		t.Fatalf("geçerli token reddedildi: %v", err)
	}
	cases := map[string]string{
		"yanlış anahtar": signJWT(t, other, good),
		"yanlış aud":     signJWT(t, k, map[string]any{"aud": "AUD2", "iss": good["iss"], "exp": good["exp"]}),
		"yanlış iss":     signJWT(t, k, map[string]any{"aud": "AUD1", "iss": "https://evil", "exp": good["exp"]}),
		"süresi dolmuş":  signJWT(t, k, map[string]any{"aud": "AUD1", "iss": good["iss"], "exp": now.Add(-time.Hour).Unix()}),
		"bozuk":          "a.b",
	}
	for name, tok := range cases {
		if err := c.verify(tok, now, keyFn); err == nil {
			t.Errorf("%s kabul edildi", name)
		}
	}
}

func TestBasicAuth(t *testing.T) {
	h := basicAuth("admin", "uzun-bir-sifre-123", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	for _, c := range []struct {
		u, p string
		set  bool
		want int
	}{{"", "", false, 401}, {"admin", "yanlis", true, 401}, {"baska", "uzun-bir-sifre-123", true, 401}, {"admin", "uzun-bir-sifre-123", true, 200}} {
		req := httptest.NewRequest("GET", "/", nil)
		if c.set {
			req.SetBasicAuth(c.u, c.p)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%q/%q: %d, beklenen %d", c.u, c.p, rec.Code, c.want)
		}
	}
}
