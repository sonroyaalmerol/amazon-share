package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestSharedAmazonProduct(t *testing.T) {
	for _, input := range []string{"https://a.co/d/Ab12Xy?tag=tracking", "a.co/d/Ab12Xy", "ask can you look up https://a.co/d/Ab12Xy?", "Check out this product!\nhttps://a.co/d/Ab12Xy"} {
		calls := 0
		client := newCatalogClient(catalogTransport(func(req *http.Request) (*http.Response, error) {
			calls++
			switch req.URL.String() {
			case "https://a.co/d/Ab12Xy":
				if req.Method != "GET" || req.Header.Get("Authorization") != "" || req.Header.Get("Cookie") != "" || req.Header.Get("Referer") != "" {
					t.Fatal("unexpected shortener request")
				}
				resp := eventPage("")
				resp.StatusCode = 301
				resp.Header = http.Header{"Location": []string{"https://www.amazon.com/dp/b012345678?tag=private"}}
				return resp, nil
			case "http://127.0.0.1:8787/v1/products/options":
				body, err := io.ReadAll(req.Body)
				if err != nil || string(body) != `{"asin":"B012345678"}` || req.Header.Get("Authorization") != "Bearer member" {
					t.Fatal("wrong product lookup")
				}
				return eventPage(`{"asin":"B012345678","title":"Canadian offer","ready":true}`), nil
			default:
				t.Fatalf("unexpected destination %s", req.URL)
				return nil, nil
			}
		}))
		chat := conversation{client: client, token: "member", agent: newShoppingAgent("unused", "")}
		chat.agent.client.Transport = catalogTransport(func(*http.Request) (*http.Response, error) { t.Fatal("link sent to model"); return nil, nil })
		if got := chat.handle(t.Context(), input, "id"); !strings.Contains(got, "Canadian offer") || calls != 2 {
			t.Fatalf("%s gave %q after %d requests", input, got, calls)
		}
	}
}

func TestShortRedirectBoundaries(t *testing.T) {
	for _, tc := range []struct {
		dest, want string
		calls      int
	}{
		{"https://www.amazon.ca/hat/dp/B012345678/ref=abc", "B012345678", 1},
		{"https://a.co/d/other", "B012345678", 2},
		{"https://a.co/d/loop", "", 3},
		{"https://amazon.ca.example.org/dp/B012345678", "", 1},
		{"https://amazon.ca:8443/dp/B012345678", "", 1},
		{"https://other@amazon.ca/dp/B012345678", "", 1},
		{"http://amazon.ca/dp/B012345678", "", 1},
		{"https://a.co/redirect/to?url=https://example.org", "", 1},
		{"http://127.0.0.1:8787/v1/orders", "", 1},
		{"https://www.amazon.ca/cart", "", 1},
	} {
		calls := 0
		tr := catalogTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			next := tc.dest
			if calls > 1 && r.URL.Path == "/d/other" {
				next = "https://amazon.ca/gp/product/B012345678"
			}
			if r.URL.Host != "a.co" && r.URL.Host != "amzn.to" {
				t.Fatal("left shortener")
			}
			resp := eventPage("")
			resp.StatusCode = 302
			resp.Header = http.Header{"Location": []string{next}}
			return resp, nil
		})
		if got := resolveShortLink(t.Context(), tr, "https://amzn.to/abcd"); got != tc.want || calls != tc.calls {
			t.Errorf("%s gave %q after %d calls", tc.dest, got, calls)
		}
	}
}
func TestShortLinkIsolation(t *testing.T) {
	client := newCatalogClient(catalogTransport(func(*http.Request) (*http.Response, error) { t.Fatal("unexpected request"); return nil, nil }))
	c := conversation{client: client}
	c.handle(t.Context(), "https://a.co/d/test", "id")
	c.token = "member"
	for _, text := range []string{"ask set 1 a.co/d/test", "address\nhttps://a.co/d/test", "https://a.co.bad/d/test", "https://a.co@other/d/test", "https://a.co:8080/d/test", "http://a.co/d/test", "https://a.co/d/test/../cart"} {
		if _, ok := c.sharedProduct(t.Context(), text); ok {
			t.Errorf("accepted %q", text)
		}
	}
	if got := c.handle(t.Context(), "https://a.co/d/abc https://amazon.ca/dp/B012345678", "id"); !strings.Contains(got, "one product") {
		t.Fatal(got)
	}
}
