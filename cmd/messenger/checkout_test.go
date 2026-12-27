package main

import (
	"context"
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
 "breakdown":[{"label":"Items (3):","amount_cents":2551},{"label":"Order Total:","amount_cents":3125},{"label":"Tax:","amount_cents":125},{"label":"Coupon","amount_cents":-50}],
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
		if s.path == "/orders" && s.body != "" {
			key = ""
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

func code(id string) string { return (&quote{ID: id}).code() }

func TestShoppingConversation(t *testing.T) {
	caps := exchange{"/capabilities", "", liveCaps}
	send := script(t,
		exchange{"/products/options", `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Hat","price":"$9.99","ready":true}`},
		exchange{"/orders", "", `{"orders":[{"id":"old","address":"Pat 1 Main","status":"delivered","quote":{}}]}`},
		exchange{"/products/options", `{"asin":"B012345679"}`, `{"asin":"B012345679","title":"Shirt","ready":true}`},
		caps, exchange{"/orders", cartJSON, "lost"}, caps, exchange{"/orders", cartJSON, quotingJSON},
		exchange{"/orders/abc", "", quotingJSON},
		exchange{"/orders/abc", "", pendingQuote("ABCDEFGHjk", time.Minute)}, caps,
		exchange{"/orders/abc/delivery", `{"quote":"ABCDEFGHjk","delivery":[{"asins":["B012345678"],"label":"Friday","price_cents":0},{"asins":["B012345679"],"label":"Tuesday","price_cents":0}]}`, quotingJSON},
		exchange{"/orders/abc", "", pendingQuote("IJKLMNOPqr", time.Minute)}, caps, caps,
		exchange{"/orders/abc/confirm", `{"quote":"IJKLMNOPqr"}`, `{"id":"abc","status":"queued"}`},
		exchange{"/orders/abc", "", `{"id":"abc","status":"shipped","tracking":[{"status":"out_for_delivery","timing":"tomorrow"}]}`},
	)
	send("help", "Amazon link", "Nothing is bought")
	send("yes", "didn't understand")
	send("checkout", "empty")
	send("asin B012345678", "Hat\nIt's $9.99", "How many")
	send("11", "1 to 10")
	send("what", "reply with a number")
	send("2", "2 × Hat", "Same address as last time?\nPat 1 Main", "check the total")
	send("https://amazon.ca/dp/B012345679", "Shirt", "full price before you buy")
	send("Yes please!", "Got it, 1 × Shirt", "Same address")
	send("hmm", "YES or NO")
	send("not yet", "saved")
	send("cart", "REMOVE 1")
	send("yes", "didn't get an answer", "won't be charged")
	send("OK", "check the total", "message you")
	send("yes", "still waiting")
	send("BUY "+code("ABCDEFGHjk"), "show you the order first", "2 × Hat · $10.00 · sold by Shop", "Items (3): $25.51\nTax: $1.25\n", "Coupon: -$0.50", "TOTAL: $31.25", "ending in 1234", "1. Package 1: Friday (free)", "BUY "+code("ABCDEFGHjk"))
	send("yes", "reply BUY "+code("ABCDEFGHjk"))
	send("buy", "reply BUY "+code("ABCDEFGHjk"))
	send("9", "STATUS")
	send("delivery 1 3", "isn't on the list")
	send("1", "new total")
	send("buy "+code("ABCDEFGHjk"), "show you the order first", "BUY "+code("IJKLMNOPqr"))
	send("buy "+code("ABCDEFGHjk"), "doesn't match", "nothing was bought")
	send("confirm", "doesn't match")
	send("Buy "+code("IJKLMNOPqr")+".", "placing your order")
	send("buy "+code("IJKLMNOPqr"), "no order ready")
	send("track abc", "*Out for delivery, tomorrow*")
}

func TestChoosingFromLists(t *testing.T) {
	const variants = `"variants":{"B012345678":{"color_name":"Black"},"B012345679":{"color_name":"Orange"}}`
	send := script(t,
		exchange{"/products/options", `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Mouse","ready":true,` + variants + `}`},
		exchange{"/products/options", `{"asin":"B012345679","variant":{"color_name":"Orange"}}`, `{"asin":"B012345679","title":"Mouse","ready":true,` + variants + `}`},
		exchange{"/orders", "", `{"orders":[{"id":"one","address":"Pat 1 Main","status":"delivered","quote":{}},{"id":"two","address":"Lee 2 Main","status":"shipped","items":[{"asin":"B012345671","quantity":2},{"asin":"B012345672","quantity":1}],"quote":{"items":[{"asin":"B012345671","title":"Hat"},{"asin":"B012345672","title":"Sock"}]}}]}`},
		exchange{"/orders", "", `{"orders":[{"id":"one","address":"Pat 1 Main","status":"delivered","quote":{}},{"id":"two","address":"Lee 2 Main","status":"shipped","items":[{"asin":"B012345671","quantity":2},{"asin":"B012345672","quantity":1}],"quote":{"items":[{"asin":"B012345671","title":"Hat"},{"asin":"B012345672","title":"Sock"}]}}]}`},
		exchange{"/capabilities", "", preview}, exchange{"/orders", `{"items":[{"asin":"B012345679","quantity":1,"variant":{"color_name":"Orange"}}],"address":"Lee 2 Main"}`, quotingJSON},
		exchange{"/orders", "", `{"orders":[{"id":"one","address":"Pat 1 Main","status":"delivered","quote":{}},{"id":"two","address":"Lee 2 Main","status":"shipped","items":[{"asin":"B012345671","quantity":2},{"asin":"B012345672","quantity":1}],"quote":{"items":[{"asin":"B012345671","title":"Hat"},{"asin":"B012345672","title":"Sock"}]}}]}`},
		exchange{"/orders/two", "", `{"id":"two","status":"delivered"}`},
	)
	send("asin B012345678", "Selected: Black", "CHOICES")
	send("colors", "1. Black\n2. Orange", "send me the number")
	send("two", "Selected: Orange")
	send("one", "1 × Mouse (Orange)", "Same address as last time?\nPat 1 Main")
	send("no", "1. Pat 1 Main\n2. Lee 2 Main")
	send("oo", "find the saved address")
	send("2", "check the total", "message you")
	send("orders", "2. *On its way*\n• 2 × Hat\n• 1 × Sock")
	send("2", "*Delivered*")
}

func TestUnclearAddressKeepsCart(t *testing.T) {
	failed := `{"id":"abc","status":"failed","problem":"address","address":"Rosa","items":[{"asin":"B012345678","quantity":2}]}`
	caps := exchange{"/capabilities", "", preview}
	send := script(t,
		exchange{"/products/options", `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Hat","ready":true}`},
		exchange{"/orders", "", `{"orders":[]}`},
		caps, exchange{"/orders", `{"items":[{"asin":"B012345678","quantity":2}],"address":"Rosa"}`, quotingJSON},
		exchange{"/orders/abc", "", failed},
		caps, exchange{"/orders", `{"items":[{"asin":"B012345678","quantity":2}],"address":"Rosa 123 Main"}`, quotingJSON},
	)
	send("asin B012345678", "How many")
	send("2", "name or street is fine")
	send("Rosa", "check the total")
	send("status", `find "Rosa"`, "postal code")
	send("Rosa 123 Main", "check the total")
}

func TestSeveralAddressesAreListed(t *testing.T) {
	failed := order{ID: "abc", Status: "failed", Problem: "address", Matches: []string{"Rosa 1 Main M1K 5J3", "Kim 1 Main M1K 5J3"}, selection: selection{Address: "1 main", Items: []line{{item{ASIN: "B012345678"}, 2}}}}
	for input, want := range map[string]string{"2": "Kim 1 Main M1K 5J3", "rosa": "Rosa 1 Main M1K 5J3", "Lee": "Lee"} {
		sent := ""
		client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
			if r.Method == "GET" {
				return eventPage(preview), nil
			}
			var body selection
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatal(err)
			}
			sent = body.Address
			return eventPage(quotingJSON), nil
		}))
		c := conversation{token: "member", sender: "123", active: "abc", client: client, db: trackingDB(t, ":memory:")}
		if !c.retry(failed) {
			t.Fatal("cart not kept")
		}
		if got := failed.addressProblem(c.lang); !strings.Contains(got, "1. Rosa 1 Main M1K 5J3\n2. Kim 1 Main M1K 5J3") {
			t.Fatal(got)
		}
		if got := c.handle(t.Context(), input, "id"); sent != want {
			t.Errorf("%q chose %q: %s", input, sent, got)
		}
	}
}

func TestLastUsedAddress(t *testing.T) {
	const orders = `{"orders":[{"id":"four","address":"Rosa","status":"failed"},{"id":"three","address":"Kim 3 Main","status":"expired","quote":{}},{"id":"two","address":"Lee 2 Main","status":"shipped","quote":{}},{"id":"one","address":"Pat 1 Main","status":"delivered","quote":{}}]}`
	send := script(t,
		exchange{"/products/options", `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Hat","ready":true}`},
		exchange{"/orders", "", orders},
		exchange{"/orders", "", orders},
		exchange{"/capabilities", "", preview}, exchange{"/orders", `{"items":[{"asin":"B012345678","quantity":1}],"address":"Pat 1 Main"}`, quotingJSON},
	)
	send("asin B012345678", "How many")
	send("1", "Same address as last time?\nLee 2 Main", "Nothing gets bought yet")
	send("no", "1. Kim 3 Main\n2. Lee 2 Main\n3. Pat 1 Main")
	send("3", "check the total")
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
	send("orders", "*Waiting for your answer*")
	send("1", "practice run")
	send("buy "+code("abcdefghij"), "practice run")
	send("yes", "practice run")
	send("edit", "2 × Hat", "Pat 1 Main", "REMOVE 1")
	send("remove 1", "B012345679")
	send("qty 1 3", "3 ×")
	send("address Pat   2 Main", "check the total")
	send("status", "practice run")
	send("no", "Nothing was bought")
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
		exchange{"/orders/abc", "", pendingQuote("abcdefghij", -time.Minute)},
		pending, caps, exchange{"/capabilities", "", preview},
		pending, caps, caps, confirm,
		pending, caps, caps, lost,
		exchange{"/orders/abc", "", `{"id":"abc","status":"review"}`},
	)
	buy := "buy " + code("abcdefghij")
	send("status ../events", "couldn't find")
	send("status abc", "run out")
	send(buy, "show you the order first")
	send("status", "BUY")
	send(buy, "can't buy right now")
	send("yes", "BUY")
	send("confirm abcdefgh", "has changed", "BUY")
	send(buy, "not sure", "don't order it again")
	send(buy, "show you the order first", "Don't order it again")
}

func TestSwitchingOrdersRequiresAnotherReview(t *testing.T) {
	send := script(t, exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}, exchange{"/capabilities", "", liveCaps}, exchange{"/orders/old", "", `{"id":"old","status":"delivered"}`},
		exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}, exchange{"/capabilities", "", liveCaps})
	send("status abc", "BUY "+code("abcdefghij"))
	send("status old", "*Delivered*", "waiting on you")
	send("buy "+code("abcdefghij"), "show you the order first", "BUY "+code("abcdefghij"))
}

func TestAnswersAreNotAskedAgain(t *testing.T) {
	const variants = `"variants":{"B012345678":{"color":"Black","size":"S"},"B012345679":{"color":"Red","size":"M"},"B012345670":{"color":"Red","size":"L"}}`
	caps := exchange{"/capabilities", "", preview}
	send := script(t,
		exchange{"/products/options", `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Hat","ready":true,` + variants + `}`},
		exchange{"/products/options", `{"asin":"B012345679","variant":{"color":"Red","size":"M"}}`, `{"asin":"B012345679","title":"Hat","ready":true,` + variants + `}`},
		exchange{"/orders", "", `{"orders":[]}`},
		caps, exchange{"/orders", `{"items":[{"asin":"B012345679","quantity":2,"variant":{"color":"Red","size":"M"}}],"address":"Pat 1 Main"}`, quotingJSON},
		exchange{"/products/options", `{"asin":"B012345671"}`, `{"asin":"B012345671","title":"Sock","ready":true}`},
		exchange{"/orders/abc", "", quotingJSON},
		exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}, caps,
		exchange{"/products/options", `{"asin":"B012345671"}`, `{"asin":"B012345671","title":"Sock","ready":true}`},
		exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}, caps,
		exchange{"/orders/abc/selection", `{"quote":"abcdefghij","items":[{"asin":"B012345678","quantity":2},{"asin":"B012345679","quantity":1},{"asin":"B012345671","quantity":3}],"address":"Pat 1 Main"}`, quotingJSON},
	)
	send("asin B012345678", "How many")
	send("2 red", "Which one")
	send("3", "Got it, 2 × Hat (Red, M).\n\nWhere should I send it?")
	send("Pat 1 Main", "check the total")
	send("asin B012345671", "How many")
	send("3", "still getting the total")
	send("status", "TOTAL")
	send("asin B012345671", "How many")
	send("3", "Got it, 3 × Sock", "check the total")
}

func TestFailedTotalKeepsCart(t *testing.T) {
	const items = `"items":[{"asin":"B012345678","quantity":2},{"asin":"B012345679","quantity":1}],"address":"Pat 1 Main"`
	caps := exchange{"/capabilities", "", liveCaps}
	send := script(t,
		exchange{"/orders/abc", "", `{"id":"abc","status":"failed",` + items + `}`},
		caps, exchange{"/orders", "{" + items + "}", quotingJSON},
	)
	send("status abc", "Nothing was bought", "try again")
	send("yes", "check the total", "message you")
}

func TestFailedTotalNotice(t *testing.T) {
	chat := &conversation{token: "member", active: "abc"}
	var got string
	notify := orderNotifications(map[string]*conversation{"123": chat}, func(_ context.Context, _, text string) error { got = text; return nil })
	failed := order{ID: "abc", Status: "failed", selection: selection{Address: "Pat 1 Main", Items: []line{{item{ASIN: "B012345678"}, 2}}}}
	if err := notify(t.Context(), "123", orderEvent{Order: failed}, "plain"); err != nil || got != tryAgain {
		t.Fatalf("got %q, %v", got, err)
	}
	if chat.step != askPrice || len(chat.draft.Items) != 1 || chat.draft.Address == "" || chat.active != "" {
		t.Fatalf("cart not kept: %+v", chat.draft)
	}
}
