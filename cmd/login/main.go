package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
)

const address = "127.0.0.1:8788"

//go:embed index.html
var index []byte

type endpoint struct {
	listen, host, origin, socket string
}

func loginEndpoint(host string) (endpoint, error) {
	if host == "" {
		return endpoint{address, address, "http://" + address, "ws://" + address}, nil
	}
	valid := regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	if len(host) > 253 || !valid.MatchString(host) {
		return endpoint{}, errors.New("LOGIN_HTTPS_HOST requires a lowercase DNS name without a scheme, port or path")
	}
	return endpoint{":8788", host, "https://" + host, "wss://" + host}, nil
}

type admin struct {
	endpoint
	mu      sync.Mutex
	token   string
	current *visit
}

type visit struct {
	*desktop
	id     string
	cancel context.CancelFunc
	timer  *time.Timer
}

func main() {
	syscall.Umask(0077)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	ep, err := loginEndpoint(os.Getenv("LOGIN_HTTPS_HOST"))
	if err != nil {
		log.Fatal(err)
	}
	a := &admin{endpoint: ep, token: rand.Text()}
	const path = "/tmp/login-url"
	if err := os.WriteFile(path, []byte(ep.origin+"/#"+a.token+"\n"), 0600); err != nil {
		log.Fatal(err)
	}
	defer os.Remove(path)
	server := http.Server{Addr: ep.listen, Handler: a, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: time.Minute}
	go func() { <-ctx.Done(); server.Close() }()
	err = server.ListenAndServe()
	a.mu.Lock()
	a.end()
	a.mu.Unlock()
	if !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}

func (a *admin) end() {
	if v := a.current; v != nil {
		a.current = nil
		v.timer.Stop()
		if v.cancel != nil {
			v.cancel()
		}
		v.close()
	}
}

func (a *admin) expire(v *visit) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.current == v {
		a.end()
	}
}

func status(private string) map[string]string {
	result := map[string]string{"amazon": "Unverified", "facebook": "No session"}
	var verified time.Time
	if data, err := os.ReadFile("state/amazon-verified.json"); err == nil && json.Unmarshal(data, &verified) == nil {
		result["amazon"] = "Last verified " + verified.UTC().Format("02 Jan 15:04 UTC")
	}
	session, err := os.Stat(filepath.Join(private, "session.json"))
	if err == nil {
		result["facebook"] = "Session saved"
	}
	path := filepath.Join(private, "messenger-status.json")
	if info, err := os.Stat(path); err == nil && time.Since(info.ModTime()) < 45*time.Second && (session == nil || !info.ModTime().Before(session.ModTime())) {
		var s struct{ Status string }
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &s) == nil {
			if label := map[string]string{"connected": "Connected", "connecting": "Connecting", "disconnected": "Disconnected", "failed": "Connection failed", "waiting": "Sign-in needed", "stopped": "Messenger stopped"}[s.Status]; label != "" {
				result["facebook"] = label
			}
		}
	}
	return result
}

func (a *admin) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; connect-src 'self' "+a.socket+"; script-src 'self' 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data: blob:; frame-ancestors 'none'; base-uri 'none'")
	if r.Host != a.host {
		http.Error(w, "Invalid host", 403)
		return
	}
	if r.Method == "GET" {
		switch {
		case r.URL.Path == "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Write(index)
			return
		case strings.HasPrefix(r.URL.Path, "/core/") || strings.HasPrefix(r.URL.Path, "/vendor/"):
			http.FileServer(http.Dir("/usr/share/novnc")).ServeHTTP(w, r)
			return
		}
	}
	if r.Header.Get("Origin") != a.origin {
		http.Error(w, "Invalid origin", 403)
		return
	}
	if r.Method == "GET" && r.URL.Path == "/screen" {
		a.screen(w, r)
		return
	}
	if r.Method != "POST" || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+a.token)) != 1 {
		http.Error(w, "Open the private link from the running login container.", 403)
		return
	}
	if r.URL.Path == "/status" {
		json.NewEncoder(w).Encode(status("/private"))
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.URL.Path == "/amazon" || r.URL.Path == "/facebook" {
		if a.current != nil {
			http.Error(w, "Another sign-in is open. Close it or wait five minutes.", 409)
			return
		}
		d, err := start(r.Context(), r.URL.Path[1:])
		if err != nil {
			log.Print(err)
			http.Error(w, "Could not open the browser. Check login service logs and stop the API for Amazon sign-in.", 503)
			return
		}
		if r.Context().Err() != nil {
			d.close()
			return
		}
		v := &visit{desktop: d, id: rand.Text()}
		a.current = v
		v.timer = time.AfterFunc(30*time.Second, func() { a.expire(v) })
		fmt.Fprint(w, v.id)
		return
	}
	v := a.current
	if v == nil || v.id != r.Header.Get("X-Visit") {
		http.Error(w, "Sign-in ended.", 409)
		return
	}
	switch r.URL.Path {
	case "/active":
		v.timer.Reset(5 * time.Minute)
	case "/finish":
		if err := v.finish(); err != nil {
			http.Error(w, err.Error(), 422)
			return
		}
		a.end()
	case "/close":
		a.end()
	default:
		http.NotFound(w, r)
	}
}

func (a *admin) screen(w http.ResponseWriter, r *http.Request) {
	a.mu.Lock()
	v := a.current
	if v == nil || v.cancel != nil || r.URL.Query().Get("id") != v.id {
		a.mu.Unlock()
		http.Error(w, "Screen unavailable", 403)
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	v.cancel = cancel
	v.timer.Reset(5 * time.Minute)
	a.mu.Unlock()
	defer a.expire(v)
	defer cancel()
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"binary"}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	if err := serveVNC(ctx, websocket.NetConn(ctx, c, websocket.MessageBinary)); err != nil && ctx.Err() == nil {
		log.Print("Remote display disconnected unexpectedly")
	}
}
