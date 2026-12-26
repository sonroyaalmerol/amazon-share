package main

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func catalogReply(ctx context.Context, client *http.Client, token, text string) string {
	return (&conversation{client: client, token: token}).handle(ctx, text, "test")
}

func TestCatalogReply(t *testing.T) {
	calls := 0
	client := newCatalogClient(catalogTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		body, err := io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil || string(body) != `{"asin":"B012345678"}` || req.Method != "POST" ||
			req.URL.String() != "http://127.0.0.1:8787/v1/products/options" ||
			req.Header.Get("Authorization") != "Bearer member" || req.Header.Get("Content-Type") != "application/json" {
			t.Fatal("unexpected catalog request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(
			`{"asin":"B012345678","title":"Hat","price":"$15","delivery":"private"}`))}, nil
	}))
	if catalogReply(t.Context(), client, "", " PING ") != "pong" || catalogReply(t.Context(), client, "", "help") == "" {
		t.Fatal("local commands failed")
	}
	for _, text := range []string{"1234567890", "B012345678", "https://amazon.ca.evil.example/dp/B012345678",
		"https://amazon.ca@evil.example/dp/B012345678", "https://amazon.ca/dp/B0123456789", "http://127.0.0.1:8787/v1/orders"} {
		if got := catalogReply(t.Context(), client, "member", text); got != notUnderstood {
			t.Errorf("unexpected reply for %q", text)
		}
	}
	if catalogReply(t.Context(), client, "", "asin B012345678") != "" || calls != 0 {
		t.Fatal("unexpected lookup")
	}
	inputs := []string{"asin B012345678", "https://amazon.ca/dp/B012345678", "https://www.amazon.ca/hat/dp/b012345678/ref=abc?tag=private",
		"https://amazon.ca/gp/product/B012345678?tag=private", "https://amazon.ca/gp/aw/d/B012345678"}
	for _, text := range inputs {
		if got := catalogReply(t.Context(), client, "member", text); !strings.HasPrefix(got, "Hat\nPrice: $15\n") {
			t.Errorf("unexpected result for %q", text)
		}
	}
	if calls != len(inputs) {
		t.Fatal("expected one lookup per product")
	}
}

func TestCatalogFailures(t *testing.T) {
	for _, tc := range []struct {
		status int
		body   string
	}{
		{307, "sensitive redirect"},
		{401, "sensitive error"},
		{200, "invalid"},
		{200, `{"asin":"B098765432","title":"other"}`},
	} {
		calls := 0
		client := newCatalogClient(catalogTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			req.Body.Close()
			return &http.Response{StatusCode: tc.status, Header: http.Header{"Location": {"/v1/orders"}},
				Body: io.NopCloser(strings.NewReader(tc.body))}, nil
		}))
		if got := catalogReply(t.Context(), client, "member", "asin B012345678"); got != "Sorry, I couldn't find that product. Please check the link or try again in a minute." || calls != 1 {
			t.Errorf("unexpected error handling for %d", tc.status)
		}
	}
}

func TestMissingPriceAndUnavailableService(t *testing.T) {
	client := newCatalogClient(catalogTransport(func(req *http.Request) (*http.Response, error) {
		req.Body.Close()
		if req.Context().Err() != nil {
			return nil, req.Context().Err()
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(
			`{"asin":"B012345678","title":"Hat"}`))}, nil
	}))
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if got := catalogReply(ctx, client, "member", "asin B012345678"); !strings.HasPrefix(got, "Hat\nI can't see the price") {
		t.Error("missing price")
	}
	cancel()
	if got := catalogReply(ctx, client, "member", "asin B012345678"); got != "Sorry, I couldn't find that product. Please check the link or try again in a minute." {
		t.Error("unexpected network error handling")
	}
}
