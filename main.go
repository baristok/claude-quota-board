// claude-quota-board: birden çok Claude aboneliğinin 5 saatlik / haftalık limitlerini
// tek sayfada gösteren küçük pano. Sadece Go standart kütüphanesi kullanır.
package main

import (
	_ "embed"
	"flag"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
)

//go:embed index.html
var indexHTML []byte

// ---------- main ----------

var pollMinutes = 5

func main() {
	health := flag.Bool("health", false, "sağlık kontrolü yap ve çık (Docker HEALTHCHECK için)")
	flag.Parse()
	listen := env("LISTEN", ":8080")
	if *health {
		port := listen[strings.LastIndex(listen, ":")+1:]
		resp, err := http.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil || resp.StatusCode != 200 {
			os.Exit(1)
		}
		os.Exit(0)
	}

	if n, err := strconv.Atoi(env("POLL_MINUTES", "5")); err == nil && n >= 1 {
		pollMinutes = n
	}
	store, err := newStore(env("DATA_DIR", "./data"))
	if err != nil {
		log.Fatal(err)
	}
	v := claudeVersion()
	if v == "" {
		log.Printf("UYARI: Claude Code (%s) çalıştırılamadı; hesap bağlama ve oturum yenileme çalışmaz", claudeBin)
		v = "2.1.334"
	} else {
		log.Printf("Claude Code %s", v)
	}
	if userAgent == "" {
		userAgent = "claude-code/" + v
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; frame-ancestors 'none'")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/status", store.handleStatus)
	mux.HandleFunc("DELETE /api/accounts/{id}", store.handleDelete)
	mux.HandleFunc("PATCH /api/accounts/{id}", requireJSON(store.handleRename))
	mux.HandleFunc("POST /api/login/start", requireJSON(store.handleLoginStart))
	mux.HandleFunc("POST /api/login/finish", requireJSON(store.handleLoginFinish))
	mux.HandleFunc("POST /api/refresh", requireJSON(store.handleRefresh))

	var app http.Handler = mux
	team, aud := os.Getenv("CF_ACCESS_TEAM_DOMAIN"), os.Getenv("CF_ACCESS_AUD")
	switch {
	case team != "" && aud != "":
		app = (&cfAccess{team: strings.TrimPrefix(strings.TrimSuffix(team, "/"), "https://"), aud: aud}).middleware(mux)
		log.Printf("Cloudflare Access doğrulaması açık (%s)", team)
	case os.Getenv("BASIC_AUTH_PASSWORD") != "":
		if len(os.Getenv("BASIC_AUTH_PASSWORD")) < 12 {
			log.Fatal("BASIC_AUTH_PASSWORD en az 12 karakter olmalı")
		}
		app = basicAuth(env("BASIC_AUTH_USER", "admin"), os.Getenv("BASIC_AUTH_PASSWORD"), mux)
		log.Printf("şifre koruması açık (kullanıcı: %s)", env("BASIC_AUTH_USER", "admin"))
	case os.Getenv("INSECURE_NO_AUTH") == "1":
		log.Printf("UYARI: kimlik doğrulama KAPALI (INSECURE_NO_AUTH=1) - sadece yerel test için")
	default:
		log.Fatal("Kimlik doğrulama ayarlanmamış: CF_ACCESS_TEAM_DOMAIN + CF_ACCESS_AUD ya da BASIC_AUTH_PASSWORD gerekli (yerel test için INSECURE_NO_AUTH=1)")
	}

	root := http.NewServeMux()
	root.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("ok")) })
	root.Handle("/", app)

	go store.loop(time.Duration(pollMinutes) * time.Minute)

	srv := &http.Server{
		Addr: listen, Handler: root,
		ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 30 * time.Second, IdleTimeout: 120 * time.Second,
	}
	log.Printf("claude-quota-board %s adresinde, %d dakikada bir yokluyor", listen, pollMinutes)
	log.Fatal(srv.ListenAndServe())
}
