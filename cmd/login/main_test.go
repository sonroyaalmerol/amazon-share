package main

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPrivateAccess(t *testing.T) {
	ep, _ := loginEndpoint("")
	a := &admin{endpoint: ep, token: "owner"}
	const origin = "http://" + address
	for _, tc := range []struct {
		method, path, host, origin, token string
		code                              int
	}{
		{"POST", "/status", address, origin, "owner", 200},
		{"POST", "/status", address, origin, "", 403},
		{"POST", "/amazon", address, "http://untrusted", "owner", 403},
		{"POST", "/facebook", address, "", "owner", 403},
		{"POST", "/status", "untrusted", origin, "owner", 403},
		{"GET", "/screen?id=unknown", address, origin, "", 403},
		{"POST", "/finish", address, origin, "owner", 409},
	} {
		req := httptest.NewRequest(tc.method, origin+tc.path, nil)
		req.Host = tc.host
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != tc.code || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%+v got %d", tc, w.Code)
		}
	}
}

func TestPrivateHTTPS(t *testing.T) {
	const host = "login.example.ts.net"
	ep, err := loginEndpoint(host)
	if err != nil || ep.listen != ":8788" || ep.origin != "https://"+host {
		t.Fatalf("unexpected endpoint %+v, %v", ep, err)
	}
	a := &admin{endpoint: ep, token: "owner"}
	for _, tc := range []struct {
		host, origin, token string
		code                int
	}{
		{host, ep.origin, "owner", 200},
		{host, ep.origin, "", 403},
		{host, "http://" + host, "owner", 403},
		{host, "https://untrusted.example", "owner", 403},
		{address, ep.origin, "owner", 403},
	} {
		req := httptest.NewRequest("POST", "http://"+tc.host+"/status", nil)
		req.Header.Set("Origin", tc.origin)
		req.Header.Set("Authorization", "Bearer "+tc.token)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, req)
		if w.Code != tc.code || !strings.Contains(w.Header().Get("Content-Security-Policy"), "connect-src 'self' wss://"+host+";") {
			t.Errorf("%+v got %d, %v", tc, w.Code, w.Header())
		}
	}
	for _, bad := range []string{"http://example.com", "example.com:443", "*.example.com", "example..com", "example.com/", "127.0.0.1", "example.com;"} {
		if _, err := loginEndpoint(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestVisitOwnership(t *testing.T) {
	closed := false
	v := &visit{id: "active", desktop: &desktop{dir: t.TempDir()}, timer: time.NewTimer(time.Hour), cancel: func() { closed = true }}
	ep, _ := loginEndpoint("")
	a := &admin{endpoint: ep, token: "owner", current: v}
	a.expire(&visit{})
	for _, tc := range []struct {
		path, id string
		code     int
	}{
		{"/amazon", "", 409}, {"/active", "other", 409}, {"/close", "other", 409}, {"/active", "active", 200}, {"/close", "active", 200},
	} {
		r := httptest.NewRequest("POST", "http://"+address+tc.path, nil)
		r.Header.Set("Origin", "http://"+address)
		r.Header.Set("Authorization", "Bearer owner")
		r.Header.Set("X-Visit", tc.id)
		w := httptest.NewRecorder()
		a.ServeHTTP(w, r)
		if w.Code != tc.code || closed != (tc.path == "/close" && tc.code == 200) {
			t.Fatalf("%+v got %d closed %v", tc, w.Code, closed)
		}
	}
	if a.current != nil {
		t.Fatal("closed visit retained")
	}
}

func TestSessionReplacement(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.json")
	heartbeat := filepath.Join(dir, "messenger-status.json")
	check := func(want string) {
		t.Helper()
		if got := status(dir)["facebook"]; got != want {
			t.Fatalf("status %q want %q", got, want)
		}
	}
	check("No session")
	if err := save(session, map[string]string{"c_user": "42"}); err != nil {
		t.Fatal(err)
	}
	old, err := os.Stat(session)
	if err != nil || old.Mode().Perm() != 0600 {
		t.Fatal("session must be private")
	}
	check("Session saved")
	if err := save(heartbeat, map[string]string{"status": "connected"}); err != nil {
		t.Fatal(err)
	}
	check("Connected")
	before := time.Now().Add(-time.Second)
	if err := os.Chtimes(heartbeat, before, before); err != nil {
		t.Fatal(err)
	}
	if err := save(session, map[string]string{"c_user": "42"}); err != nil {
		t.Fatal(err)
	}
	next, err := os.Stat(session)
	if err != nil || os.SameFile(old, next) {
		t.Fatal("session was not replaced")
	}
	check("Session saved")
}
