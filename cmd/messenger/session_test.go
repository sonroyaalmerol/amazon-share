package main

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"
)

func TestSessionValidation(t *testing.T) {
	t.Chdir(t.TempDir())
	cfg, err := readConfig(strings.NewReader(`{"members":{"234":""}}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, value := range []string{
		`{"c_user":"234","xs":"secret","datr":"secret"}`,
		`{"c_user":"123","xs":"secret"}`,
		`{"c_user":"123","xs":"secret","datr":"secret"} {}`,
	} {
		if err := os.WriteFile("session.json", []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := cfg.withSession(); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("invalid session accepted or leaked")
		}
	}
	if err := os.WriteFile("session.json", []byte(`{"c_user":"123","xs":"secret","datr":"secret"}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod("session.json", 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.withSession(); err == nil {
		t.Fatal("public file accepted")
	}
}

func TestSessionLifecycle(t *testing.T) {
	t.Chdir(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ticks := make(chan time.Time)
	done := make(chan error, 1)
	started := make(chan string, 1)
	go func() {
		done <- supervise(ctx, config{}, ticks, func(ctx context.Context, cfg config, report func(string)) error {
			value := cfg.Cookies["xs"]
			started <- value
			if value == "failed" {
				return context.Canceled
			}
			report("connected")
			<-ctx.Done()
			return nil
		})
	}()
	check := func(want string) {
		t.Helper()
		for {
			select {
			case ticks <- time.Now():
			case err := <-done:
				t.Fatalf("supervisor exited early: %v", err)
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", want)
			}
			data, err := os.ReadFile("messenger-status.json")
			if err != nil {
				t.Fatal(err)
			}
			var state map[string]string
			if err := json.Unmarshal(data, &state); err != nil || len(state) != 1 {
				t.Fatal("invalid status")
			}
			if state["status"] == want {
				return
			}
		}
	}
	check("waiting")
	for _, value := range []string{"first", "failed", "replacement"} {
		if err := os.WriteFile("new", []byte(`{"c_user":"123","xs":"`+value+`","datr":"private"}`), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename("new", "session.json"); err != nil {
			t.Fatal(err)
		}
		select {
		case ticks <- time.Now():
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case got := <-started:
			if got != value {
				t.Fatal("unexpected session")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		if value == "failed" {
			check("failed")
		} else {
			check("connected")
		}
	}
	if err := os.Remove("session.json"); err != nil {
		t.Fatal(err)
	}
	check("waiting")
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile("messenger-status.json")
	if err != nil || strings.TrimSpace(string(data)) != `{"status":"stopped"}` {
		t.Fatal("expected stopped state")
	}
}
