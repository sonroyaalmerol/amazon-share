package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/orders"
)

func TestConfiguration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	for _, test := range []struct {
		input string
		mode  os.FileMode
		valid bool
	}{
		{`{"listen":"127.0.0.1:8080"}`, 0600, true},
		{`{"listen":"0.0.0.0:8080"}`, 0600, false},
		{`{"listen":"localhost:8080"}`, 0600, false},
		{`{"live":true,"typo":true}`, 0600, false},
		{`{"listen":"127.0.0.1:8080","members":[{"max_cents":1}]}`, 0600, false},
		{`{} {}`, 0600, false},
		{`{}`, 0644, false},
	} {
		if err := os.WriteFile(path, []byte(test.input), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(path, test.mode); err != nil {
			t.Fatal(err)
		}
		cfg, err := readConfig(path)
		if (err == nil) != test.valid || (test.valid && cfg.Live) {
			t.Fatalf("%s mode %o: %v", test.input, test.mode, err)
		}
	}
}

func TestPreviewRejectsOldArity(t *testing.T) {
	if err := run(t.Context(), filepath.Join(t.TempDir(), "config.json"), []string{"preview", "1", "B012345678"}); err != errUsage {
		t.Fatalf("got %v, want usage error", err)
	}
}

func writeExampleConfig(t *testing.T, path string) string {
	t.Helper()
	example, err := os.ReadFile("../../config.example.json")
	if err != nil {
		t.Fatal(err)
	}
	token := strings.Repeat("a", 64)
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(example), "CHANGE_ME", token)), 0600); err != nil {
		t.Fatal(err)
	}
	return token
}

func TestPreviewRejectsBlankAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	err := run(t.Context(), path, []string{"preview", "1", " ", "B012345678"})
	if !errors.Is(err, orders.ErrAddress) {
		t.Fatalf("got %v, want address error", err)
	}
}

func TestOfflineServer(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	token := writeExampleConfig(t, path)
	cfg, err := readConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Live {
		t.Fatal("example enables purchases")
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, listener) }()
	client := http.Client{Timeout: 3 * time.Second}
	for _, test := range []struct {
		key    string
		status int
	}{{"", 401}, {token, 200}} {
		req, err := http.NewRequest("GET", "http://"+listener.Addr().String()+"/v1/orders", nil)
		if err != nil {
			t.Fatal(err)
		}
		if test.key != "" {
			req.Header.Set("Authorization", "Bearer "+test.key)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != test.status {
			t.Fatalf("got %d, want %d", resp.StatusCode, test.status)
		}
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "state", "orders.db")); err != nil {
		t.Fatal(err)
	}
}
