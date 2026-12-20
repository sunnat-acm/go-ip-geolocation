package main

import (
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

type app struct {
	mu       sync.RWMutex
	store    map[string]string
	events   []map[string]any
	webhooks []map[string]any
	monitors map[string]map[string]any
	client   *http.Client
}

func newApp() *app {
	return &app{
		store:    make(map[string]string),
		events:   make([]map[string]any, 0),
		webhooks: make([]map[string]any, 0),
		monitors: make(map[string]map[string]any),
		client:   &http.Client{Timeout: 12 * time.Second},
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	defer r.Body.Close()
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := decoder.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid JSON", "details": err.Error()})
		return false
	}
	return true
}

func (a *app) proxy(w http.ResponseWriter, r *http.Request, base string, extra url.Values) {
	u, err := url.Parse(base)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "invalid upstream URL"})
		return
	}
	q := u.Query()
	for k, values := range extra {
		for _, value := range values {
			q.Add(k, value)
		}
	}
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(r.Context(), http.MethodGet, u.String(), nil)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "could not create upstream request"})
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "go-ip-geolocation/1.0")
	resp, err := a.client.Do(req)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "upstream request failed", "details": err.Error()})
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"error": "could not read upstream response"})
		return
	}
	w.Header().Set("Content-Type", "application/json")
	status := resp.StatusCode
	if status < 200 || status >= 300 {
		status = http.StatusBadGateway
	}
	w.WriteHeader(status)
	var payload any
	if json.Unmarshal(body, &payload) == nil {
		_ = json.NewEncoder(w).Encode(payload)
	} else {
		_ = json.NewEncoder(w).Encode(map[string]any{"error": "invalid upstream response"})
	}
}

func randomString(n int) (string, error) {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b), nil
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "go-ip-geolocation", "time": time.Now().UTC()})
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			writeJSON(w, http.StatusOK, map[string]any{"name": "go-ip-geolocation", "description": "An IP geolocation REST API backed by ipapi.co.", "docs": "/health"})
			return
		}
		if r.URL.Path == "/lookup" {
			ip := r.URL.Query().Get("ip")
			if ip == "" {
				ip = ""
			}
			a.proxy(w, r, "https://ipapi.co/"+url.PathEscape(ip)+"/json/", nil)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]any{"error": "not found"})
	})
	return mux
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}
	a := newApp()
	server := &http.Server{
		Addr:              ":" + port,
		Handler:           a.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	fmt.Printf("%s listening on http://localhost:%s\n", "go-ip-geolocation", port)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		fmt.Fprintf(os.Stderr, "server error: %v\n", err)
		os.Exit(1)
	}
}
