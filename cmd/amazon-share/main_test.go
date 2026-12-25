package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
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

func TestPreviewRejectsExtraArgument(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	order := writeOrderFile(t, `{"items":[{"asin":"B012345678","quantity":1}]}`)
	err := run(t.Context(), path, []string{"preview", "1", " ", order, "extra"})
	if err != errUsage {
		t.Fatalf("want errUsage for a fifth preview argument, got %v", err)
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

func writeOrderFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "order.json")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestPreviewRejectsBlankAddress(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	order := writeOrderFile(t, `{"items":[{"asin":"B012345678","quantity":1}]}`)
	err := run(t.Context(), path, []string{"preview", "1", " ", order})
	if !errors.Is(err, orders.ErrAddress) {
		t.Fatalf("got %v, want address error", err)
	}
}

func TestPreviewRejectsOldItemFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	order := writeOrderFile(t, `{"asin":"B012345678"}`)
	err := run(t.Context(), path, []string{"preview", "1", " ", order})
	if !errors.Is(err, errOrderFile) {
		t.Fatalf("want the old item file rejected with errOrderFile, got %v", err)
	}
}

func TestPreviewRejectsTooManyLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	items := make([]string, 11)
	for i := range items {
		items[i] = `{"asin":"B0123456` + fmt.Sprintf("%02d", i) + `","quantity":1}`
	}
	order := writeOrderFile(t, `{"items":[`+strings.Join(items, ",")+`]}`)
	err := run(t.Context(), path, []string{"preview", "1", " ", order})
	if !errors.Is(err, errOrderLines) {
		t.Fatalf("want eleven lines rejected with errOrderLines, got %v", err)
	}
}

func TestPreviewDecodesDeliveryChoices(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	order := writeOrderFile(t, `{"items":[{"asin":"B012345678","quantity":1}],"delivery":[{"asins":["B012345678"],"label":"Tomorrow","price_cents":599}]}`)
	err := run(t.Context(), path, []string{"preview", "1", " ", order})
	if !errors.Is(err, orders.ErrAddress) {
		t.Fatalf("want delivery choices decoded and validated, then the blank address rejected, got %v", err)
	}
}

func TestPreviewRejectsUnknownDeliveryField(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	order := writeOrderFile(t, `{"items":[{"asin":"B012345678","quantity":1}],"delivery":[{"asins":["B012345678"],"label":"Tomorrow","cost":599}]}`)
	err := run(t.Context(), path, []string{"preview", "1", " ", order})
	if !errors.Is(err, errOrderFile) {
		t.Fatalf("want an unknown delivery field rejected with errOrderFile, got %v", err)
	}
}

func TestPreviewRejectsInvalidDeliveryChoice(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	writeExampleConfig(t, path)
	for _, test := range []struct {
		name      string
		delivery  string
		wantError error
	}{
		{"option for an ASIN not in the order", `[{"asins":["B012345679"],"label":"Tomorrow","price_cents":0}]`, errDeliveryChoices},
		{"empty label", `[{"asins":["B012345678"],"label":"","price_cents":0}]`, errDeliveryChoices},
		{"negative price", `[{"asins":["B012345678"],"label":"Tomorrow","price_cents":-1}]`, errDeliveryChoices},
	} {
		t.Run(test.name, func(t *testing.T) {
			order := writeOrderFile(t, `{"items":[{"asin":"B012345678","quantity":1}],"delivery":`+test.delivery+`}`)
			err := run(t.Context(), path, []string{"preview", "1", " ", order})
			if !errors.Is(err, test.wantError) {
				t.Fatalf("want %v for %s, got %v", test.wantError, test.name, err)
			}
		})
	}
}

func TestExampleOrderFile(t *testing.T) {
	f, err := os.Open("../../examples/order.json")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var body struct {
		Items []amazon.Line `json:"items"`
	}
	dec := json.NewDecoder(f)
	dec.DisallowUnknownFields()
	if dec.Decode(&body) != nil || dec.Decode(new(any)) != io.EOF {
		t.Fatal("example order file does not decode as an order file")
	}
	if !amazon.ValidLines(body.Items) {
		t.Fatal("example order file should hold valid order lines")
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
