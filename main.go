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

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", store.handleStatus)
	mux.HandleFunc("DELETE /api/accounts/{id}", store.handleDelete)
	mux.HandleFunc("PATCH /api/accounts/{id}", requireJSON(store.handleRename))
	mux.HandleFunc("POST /api/refresh", requireJSON(store.handleRefresh))

	var app http.Handler = mux
	switch {
	case os.Getenv("INSECURE_NO_AUTH") == "1":
		log.Printf("UYARI: kimlik doğrulama KAPALI (INSECURE_NO_AUTH=1) - sadece yerel test için")
	default:
		log.Fatal("Kimlik doğrulama henüz yok: yalnız yerel test için INSECURE_NO_AUTH=1 ile çalışır")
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
