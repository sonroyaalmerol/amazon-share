package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

const (
	cartJSON    = `{"items":[{"asin":"B012345678","quantity":2},{"asin":"B012345679","quantity":1}],"address":"Pat 1 Main"}`
	pendingJSON = `{"id":"abc","status":"pending","items":[{"asin":"B012345678","quantity":2},{"asin":"B012345679","quantity":1}],"address":"Pat 1 Main",
 "quote":{"id":"%s","expires_at":"%s","total_cents":3125,"shipping_cents":499,
 "items":[{"asin":"B012345678","title":"Hat","seller":"Shop","price_cents":1000}],
 "breakdown":[{"label":"Tax","amount_cents":125},{"label":"Coupon","amount_cents":-50}],
 "shipments":[{"asins":["B012345678"],"options":[{"label":"Monday","price_cents":499},{"label":"Friday","price_cents":0}],"selected":{"label":"Monday","price_cents":499}},
 {"asins":["B012345679"],"options":[{"label":"Tuesday","price_cents":0}],"selected":{"label":"Tuesday","price_cents":0}}]}}`
	preview     = `{"live":false,"currency":"CAD","card_last_four":"1234"}`
	liveCaps    = `{"live":true,"currency":"CAD","card_last_four":"1234"}`
	quotingJSON = `{"id":"abc","status":"quoting"}`
)

type exchange struct{ path, body, result string }

func pendingQuote(id string, delta time.Duration) string {
	return fmt.Sprintf(pendingJSON, id, time.Now().Add(delta).UTC().Format(time.RFC3339))
}
func script(t *testing.T, steps ...exchange) func(string, ...string) {
	t.Helper()
	key := ""
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		t.Helper()
		if len(steps) == 0 {
			t.Fatalf("unexpected %s %s", r.Method, r.URL.Path)
		}
		s := steps[0]
		steps = steps[1:]
		if r.URL.String() != "http://127.0.0.1:8787/v1"+s.path || r.Header.Get("Authorization") != "Bearer member" {
			t.Fatalf("wrong route or member %s, wanted %s", r.URL, s.path)
		}
		if s.body != "" {
			defer r.Body.Close()
			var got, want any
			if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&got) != nil || json.Unmarshal([]byte(s.body), &want) != nil || !reflect.DeepEqual(got, want) {
				t.Fatalf("%s sent %v, want %s", s.path, got, s.body)
			}
			if s.path == "/orders" {
				k := r.Header.Get("Idempotency-Key")
				if k == "" || len(k) > 128 || key != "" && key != k {
					t.Fatal("unsafe retry key")
				}
				key = k
			}
		} else if r.Method != "GET" {
			t.Fatal("expected GET")
		}
		switch s.result {
		case "lost":
			return nil, errors.New("private transport failure")
		case "stale":
			return &http.Response{StatusCode: 409, Body: io.NopCloser(strings.NewReader("private"))}, nil
		}
		return eventPage(s.result), nil
	}))
	t.Cleanup(func() {
		if len(steps) > 0 {
			t.Errorf("%d requests missing, first %s", len(steps), steps[0].path)
		}
	})
	chat := conversation{client: client, sender: "123", token: "member", db: trackingDB(t, ":memory:")}
	num := 0
	return func(text string, wants ...string) {
		t.Helper()
		num++
		got := chat.handle(t.Context(), text, fmt.Sprint(num))
		if strings.Contains(got, "private") {
			t.Fatal("leaked private error")
		}
		for _, want := range wants {
			if !strings.Contains(got, want) {
				t.Fatalf("%s gave %q, expected %q", text, got, want)
			}
		}
	}
}

func TestShoppingConversation(t *testing.T) {
	caps := exchange{"/capabilities", "", liveCaps}
	send := script(t,
		exchange{"/products/options", `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Hat","ready":true}`},
		exchange{"/products/options", `{"asin":"B012345679"}`, `{"asin":"B012345679","title":"Shirt","ready":true}`},
		exchange{"/orders", "", `{"orders":[{"id":"old","address":"Pat 1 Main","status":"delivered"}]}`},
		caps, exchange{"/orders", cartJSON, "lost"}, caps, exchange{"/orders", cartJSON, quotingJSON},
		exchange{"/orders/abc", "", quotingJSON},
		exchange{"/orders/abc", "", pendingQuote("ABCDEFGHjk", time.Minute)}, caps,
		exchange{"/orders/abc/delivery", `{"quote":"ABCDEFGHjk","delivery":[{"asins":["B012345678"],"label":"Friday","price_cents":0},{"asins":["B012345679"],"label":"Tuesday","price_cents":0}]}`, quotingJSON},
		exchange{"/orders/abc", "", pendingQuote("IJKLMNOPqr", time.Minute)}, caps, caps,
		exchange{"/orders/abc/confirm", `{"quote":"IJKLMNOPqr"}`, `{"id":"abc","status":"queued"}`},
		exchange{"/orders/abc", "", `{"id":"abc","status":"shipped","tracking":[{"status":"out_for_delivery","timing":"tomorrow"}]}`},
	)
	send("help", "checkout")
	send("checkout", "empty")
	send("asin B012345678", "Hat")
	send("buy", "1 × B012345678")
	send("add", "Already")
	send("qty 1 11", "1 to 10")
	send("qty 1 2", "2 ×")
	send("https://amazon.ca/dp/B012345679", "Shirt")
	send("buy", "already")
	send("add", "Shirt")
	send("remove 2", "Hat")
	send("add", "2. 1 ×")
	send("address 1", "addresses first")
	send("addresses", "Pat 1 Main")
	send("address 1", "Ship to Pat 1 Main")
	send("checkout", "retry")
	send("checkout", "quoting")
	send("status", "Waiting")
	send("confirm ABCDEFGH", "review")
	send("status", "Hat", "2 ×", "Shop", "Tax $1.25", "Coupon -$0.50", "Total CAD $31.25", "ending in 1234", "Friday $0.00", "confirm ABCDEFGH")
	send("delivery 1 3", "numbers")
	send("delivery 1 2", "quoting")
	send("confirm ABCDEFGH", "review")
	send("status", "confirm IJKLMNOP")
	send("confirm ABCDEFGH", "Incorrect")
	send("confirm", "Incorrect")
	send("confirm IJKLMNOP", "queued")
	send("confirm IJKLMNOP", "review")
	send("track abc", "shipped", "out for delivery tomorrow")
}

func TestEditAndCancelPreview(t *testing.T) {
	caps := exchange{"/capabilities", "", preview}
	pending := exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}
	send := script(t,
		exchange{"/orders", "", `{"orders":[{"id":"abc","status":"pending"}]}`},
		pending, caps, pending, caps,
		exchange{"/orders/abc/selection", `{"quote":"abcdefghij","items":[{"asin":"B012345679","quantity":3}],"address":"Pat 2 Main"}`, quotingJSON},
		exchange{"/orders/abc", "", pendingQuote("klmnopqrst", time.Minute)}, caps,
		exchange{"/orders/abc/cancel", `{"quote":"klmnopqrst"}`, `{"id":"abc","status":"cancelled"}`},
	)
	send("orders", "abc")
	send("status abc", "Preview only")
	send("confirm abcdefgh", "disabled")
	send("edit", "Pat 1 Main")
	send("remove 1", "B012345679")
	send("qty 1 3", "3 ×")
	send("address Pat   2 Main", "Pat 2 Main")
	send("checkout", "quoting")
	send("status", "Preview only")
	send("cancel", "No purchase")
	send("cart", "empty")
}
func TestUnsafeConfirmation(t *testing.T) {
	caps := exchange{"/capabilities", "", liveCaps}
	pending := exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}
	confirm := exchange{"/orders/abc/confirm", `{"quote":"abcdefghij"}`, "stale"}
	lost := confirm
	lost.result = "lost"
	send := script(t,
		exchange{"/orders/abc", "", pendingQuote("abcdefghij", -time.Minute)},
		pending, caps, exchange{"/capabilities", "", preview},
		pending, caps, caps, confirm,
		pending, caps, caps, lost,
		exchange{"/orders/abc", "", `{"id":"abc","status":"review"}`},
	)
	send("status ../events", "not found")
	send("status abc", "expired")
	send("confirm abcdefgh", "review")
	send("status", "confirm")
	send("confirm abcdefgh", "unavailable")
	send("status", "confirm")
	send("confirm abcdefgh", "expired")
	send("status", "confirm")
	send("confirm abcdefgh", "uncertain")
	send("confirm abcdefgh", "review")
	send("status", "Do not order again")
}

func TestSwitchingOrdersRequiresAnotherReview(t *testing.T) {
	send := script(t, exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}, exchange{"/capabilities", "", liveCaps}, exchange{"/orders/old", "", `{"id":"old","status":"delivered"}`})
	send("status abc", "confirm abcdefgh")
	send("status old", "delivered", "resume")
	send("confirm abcdefgh", "review")
	send("cancel", "review")
	send("delivery 1 2", "review")
}
