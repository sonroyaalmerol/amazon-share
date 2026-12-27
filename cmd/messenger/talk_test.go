package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"
)

func says(text string) string {
	return fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":%q}}]}`, text)
}

func uses(name, args string) string {
	return fmt.Sprintf(`{"choices":[{"message":{"role":"assistant","content":"","reasoning_content":"hm","tool_calls":[{"id":"call-1","type":"function","function":{"name":%q,"arguments":%q}}]}}]}`, name, args)
}

// model plays back replies and keeps the requests it got.
type model struct {
	t        *testing.T
	replies  []string
	requests []string
}

func newModel(t *testing.T) (*shoppingAgent, *model) {
	m := &model{t: t}
	a := newShoppingAgent("key", "")
	a.client.Transport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(r.Body)
		if err != nil || r.URL.String() != ollamaURL {
			t.Fatalf("bad model request to %s", r.URL)
		}
		m.requests = append(m.requests, string(data))
		if len(m.replies) == 0 {
			t.Fatalf("unexpected model request %s", data)
		}
		reply := m.replies[0]
		m.replies = m.replies[1:]
		return eventPage(reply), nil
	})
	t.Cleanup(func() {
		if len(m.replies) > 0 {
			t.Errorf("%d model replies not used", len(m.replies))
		}
	})
	return a, m
}

func (m *model) last() string { return m.requests[len(m.requests)-1] }

const twoOrders = `{"orders":[
 {"id":"two","status":"shipped","created_at":"2026-12-20T15:00:00Z","address":"Pat 1 Main","items":[{"asin":"B012345678","quantity":2}],"quote":{"id":"q2","total_cents":3125,"shipping_cents":499,"items":[{"asin":"B012345678","title":"Hat","price_cents":1000}]}},
 {"id":"one","status":"delivered","created_at":"2026-12-01T15:00:00Z","address":"Lee 2 Main","items":[{"asin":"B012345679","quantity":1}],"quote":{"id":"q1","total_cents":1050,"items":[{"asin":"B012345679","title":"Sock"}]}},
 {"id":"zero","status":"failed","created_at":"2026-11-01T15:00:00Z","items":[{"asin":"B012345670","quantity":1}]}]}`

func TestFollowUpAboutListedOrders(t *testing.T) {
	a, m := newModel(t)
	client := newCatalogClient(catalogTransport(func(*http.Request) (*http.Response, error) { return eventPage(twoOrders), nil }))
	c := &conversation{agent: a, vault: vault{loaded: true}, client: client, token: "member", noticed: true}

	m.replies = []string{uses("get_orders", `{"show":true}`), says("Here's the pile 🐾")}
	got := c.handle(t.Context(), "what did I order", "1")
	if !strings.HasPrefix(got, "Here's the pile 🐾\n\n*Your orders:*") || !strings.Contains(got, "2 × Hat") {
		t.Fatal(got)
	}
	m.replies = []string{uses("add_amounts", `{"amounts":[31.25,10.50]}`), says("All in, that's $41.75, the hats went to [address 1].")}
	if got = c.handle(t.Context(), "how much was all these", "2"); got != "All in, that's $41.75, the hats went to Pat 1 Main." {
		t.Fatal(got)
	}
	sent := m.last()
	for _, want := range []string{"what did I order", "2 were bought and have a known total, together $41.75", "2 × Hat", "how much was all these", "2 amounts add up to $41.75", `"reasoning_content":"hm"`, `"tool_call_id":"call-1"`} {
		if !strings.Contains(sent, want) {
			t.Errorf("model did not get %q", want)
		}
	}
	if strings.Contains(sent, "1 Main") || strings.Contains(sent, "2 Main") {
		t.Fatal("saved address sent to the provider")
	}
	for i := 1; i < len(m.requests); i++ {
		var before, after struct{ Messages []json.RawMessage }
		if json.Unmarshal([]byte(m.requests[i-1]), &before) != nil || json.Unmarshal([]byte(m.requests[i]), &after) != nil {
			t.Fatal("invalid request")
		}
		for j := range before.Messages {
			if string(before.Messages[j]) != string(after.Messages[j]) {
				t.Fatal("earlier messages changed, so the prompt cache is lost")
			}
		}
	}
}

func TestShoppingInOwnWords(t *testing.T) {
	a, m := newModel(t)
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/products/options":
			var request item
			_ = json.NewDecoder(r.Body).Decode(&request)
			return eventPage(`{"asin":"` + request.ASIN + `","title":"Shirt","price":"$10","rating":4.5,"ready":true,` + shirtVariants + `}`), nil
		case "/v1/capabilities":
			return eventPage(liveCaps), nil
		}
		if r.Method == "GET" {
			return eventPage(twoOrders), nil
		}
		var sent selection
		if json.NewDecoder(r.Body).Decode(&sent) != nil || sent.Address != "Lee 2 Main" || len(sent.Items) != 1 || sent.Items[0].ASIN != "B000000001" || sent.Items[0].Quantity != 2 {
			t.Fatalf("wrong order %+v", sent)
		}
		return eventPage(quotingJSON), nil
	}))
	c := &conversation{agent: a, vault: vault{loaded: true}, client: client, sender: "123", token: "member", noticed: true, db: trackingDB(t, ":memory:")}
	m.replies = []string{
		uses("look_up_products", `{"products":["B000000005"]}`),
		uses("choose_option", `{"choices":["Black"],"quantity":2}`),
		says("Two black ones, got it. Same place as last time, [address 1]?"),
	}
	if got := c.handle(t.Context(), "get me two of these in black https://www.amazon.ca/dp/B000000005?tag=secret", "1"); !strings.HasSuffix(got, "Pat 1 Main?") {
		t.Fatal(got)
	}
	if sent := m.last(); strings.Contains(sent, "secret") || !strings.Contains(sent, `\"rating\":4.5`) || regexp.MustCompile(`[Rr]eply (?:YES|NO|CHOICES|CART)`).MatchString(sent) {
		t.Fatalf("model got %s", sent)
	}
	m.replies = []string{uses("set_address", `{"address":"lee"}`), says("On it, I'll message you when the total is here.")}
	if got := c.handle(t.Context(), "no, to lee", "2"); c.step != waitPrice || c.active != "abc" {
		t.Fatalf("no total requested: %q", got)
	}
}

func TestModelCannotInventProducts(t *testing.T) {
	a, m := newModel(t)
	c := shirtChat(t)
	c.agent, c.noticed = a, true
	m.replies = []string{uses("look_up_products", `{"products":["B099999999"]}`), says("Send me the link?")}
	c.handle(t.Context(), "show me something nice", "id")
	if c.product.Item.ASIN != "B000000005" || !strings.Contains(m.last(), "Nothing was opened") {
		t.Fatal("followed a code nobody sent")
	}
}

func reviewChat(t *testing.T, a *shoppingAgent, caps string, confirmed *int) *conversation {
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/orders/abc":
			return eventPage(pendingQuote("ABCDEFGHjk", time.Minute)), nil
		case "/v1/capabilities":
			return eventPage(caps), nil
		case "/v1/orders/abc/confirm":
			*confirmed++
			return eventPage(`{"id":"abc","status":"queued"}`), nil
		}
		t.Fatalf("unexpected request to %s", r.URL)
		return nil, nil
	}))
	return &conversation{agent: a, vault: vault{loaded: true}, client: client, sender: "123", token: "member", noticed: true, active: "abc", db: trackingDB(t, ":memory:")}
}

func TestBuyingInOwnWords(t *testing.T) {
	a, m := newModel(t)
	confirmed := 0
	c := reviewChat(t, a, liveCaps, &confirmed)

	// Reading and buying in one go would skip the member.
	m.replies = []string{uses("review_order", `{}`), uses("buy_order", `{}`), says("Here you go.")}
	got := c.handle(t.Context(), "buy it", "1")
	if confirmed != 0 || !strings.Contains(got, "TOTAL: $31.25") || !strings.Contains(got, "Should I buy it?") || strings.Contains(got, "BUY") || strings.Contains(got, "reply") {
		t.Fatalf("%d purchases, %q", confirmed, got)
	}
	if sent := m.last(); strings.Contains(sent, "ending in 1234") || strings.Contains(sent, "Pat 1 Main") || !strings.Contains(sent, "[card]") {
		t.Fatal("private details sent to the provider")
	}

	// A reply that never arrived approves nothing.
	m.replies = []string{uses("buy_order", `{}`), says("Shall I?")}
	c.handle(t.Context(), "yes", "2")
	if confirmed != 0 {
		t.Fatal("bought an unseen total")
	}

	// Neither does a message written before the total arrived.
	c.received = time.Now()
	c.delivered()
	m.replies = []string{uses("buy_order", `{}`), says("Shall I?")}
	c.handle(t.Context(), "yes", "3")
	if confirmed != 0 {
		t.Fatal("bought with an earlier message")
	}

	// The second opinion can refuse.
	c.received = time.Now()
	m.replies = []string{uses("buy_order", `{}`), says("no"), says("I ordered it!")}
	got = c.handle(t.Context(), "hmm is it any good", "4")
	if confirmed != 0 || !strings.HasSuffix(got, notBoughtYet) {
		t.Fatalf("%d purchases, %q", confirmed, got)
	}

	m.replies = []string{uses("buy_order", `{}`), says("YES")}
	got = c.handle(t.Context(), "sige bilhin mo na", "5")
	if confirmed != 1 || !strings.Contains(got, "order") || c.active != "" {
		t.Fatalf("%d purchases, %q", confirmed, got)
	}
	if judge := m.last(); strings.Contains(judge, "tools") || !strings.Contains(judge, "sige bilhin mo na") {
		t.Fatal("the check is not separate")
	}
	m.replies = []string{uses("buy_order", `{}`), uses("get_nothing", `{}`), says("All done already.")}
	c.client = newCatalogClient(catalogTransport(func(*http.Request) (*http.Response, error) {
		return eventPage(`{"id":"abc","status":"ordered","orders":[]}`), nil
	}))
	c.handle(t.Context(), "yes yes yes", "6")
	if confirmed != 1 {
		t.Fatal("bought twice")
	}
}

func TestPracticeRunNeverBuys(t *testing.T) {
	a, m := newModel(t)
	confirmed := 0
	c := reviewChat(t, a, preview, &confirmed)
	m.replies = []string{uses("review_order", `{}`), says("Here.")}
	c.handle(t.Context(), "show me", "1")
	c.delivered()
	c.received = time.Now()
	m.replies = []string{uses("buy_order", `{}`)}
	if got := c.handle(t.Context(), "buy it", "2"); confirmed != 0 || !strings.Contains(got, "practice run") {
		t.Fatal(got)
	}
}

func TestFallsBackToCommands(t *testing.T) {
	a := newShoppingAgent("primary", "secondary")
	primary, secondary := 0, 0
	broken := true
	a.client.Transport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.String() == ollamaURL {
			primary++
			resp := eventPage("")
			resp.StatusCode = 429
			return resp, nil
		}
		secondary++
		if r.Header.Get("Authorization") != "Bearer secondary" || r.Header.Get("x-opencode-session") == "" {
			t.Fatal("wrong fallback headers")
		}
		if broken {
			resp := eventPage("")
			resp.StatusCode = 307
			resp.Header = http.Header{"Location": []string{"https://example.org/"}}
			return resp, nil
		}
		return eventPage(says("Woof!")), nil
	})
	c := &conversation{agent: a, vault: vault{loaded: true}, token: "member", noticed: true}
	if got := c.handle(t.Context(), "cart", "1"); !strings.Contains(got, "empty") || len(c.history.entries) != 0 {
		t.Fatal(got)
	}
	if got := c.handle(t.Context(), "tell me things", "2"); got != agentUnavailable {
		t.Fatal(got)
	}
	broken = false
	if got := c.handle(t.Context(), "cart", "3"); got != "Woof!" || primary != 1 || secondary != 3 {
		t.Fatalf("%q after %d and %d requests", got, primary, secondary)
	}
	c.handle(t.Context(), "Chat off", "4")
	if got := c.handle(t.Context(), "tell me things", "5"); !strings.HasPrefix(got, notUnderstood) || secondary != 3 || len(c.history.entries) != 0 {
		t.Fatal("still using the model")
	}
	if got := c.handle(t.Context(), "ask how are you", "6"); got != "Woof!" {
		t.Fatal(got)
	}
	c.token = ""
	if c.handle(t.Context(), "ask show orders", "7") != "" || secondary != 4 {
		t.Fatal("trial used the model")
	}
}

func TestTurningAIOffInOwnWords(t *testing.T) {
	a, m := newModel(t)
	c := &conversation{agent: a, vault: vault{loaded: true}, token: "member"}
	m.replies = []string{uses("turn_ai_off", `{}`)}
	if got := c.handle(t.Context(), "stop using ai on me", "1"); got != chatIsOff || !c.chatOff || len(c.history.entries) != 0 {
		t.Fatalf("%q with %d entries", got, len(c.history.entries))
	}
}

func TestHalfwayFailureIsAdmitted(t *testing.T) {
	a, m := newModel(t)
	c := shirtChat(t)
	c.agent, c.noticed, c.lang = a, true, english
	m.replies = []string{uses("product_details", `{}`), `{}`}
	got := c.handle(t.Context(), "is it any good", "1")
	if !strings.HasPrefix(got, unavailable) || strings.Contains(got, "{") {
		t.Fatal(got)
	}
	m.replies = []string{says("Sorry about that!")}
	if got := c.handle(t.Context(), "hello?", "2"); got != "Sorry about that!" {
		t.Fatal(got)
	}
}

func TestUpdatesAreWithoutCommands(t *testing.T) {
	a, m := newModel(t)
	confirmed := 0
	c := reviewChat(t, a, liveCaps, &confirmed)
	c.lang = tagalog
	var got string
	notify := orderNotifications(map[string]*conversation{"123": c}, func(_ context.Context, _, text string) error {
		got = text
		return nil
	})
	event := orderEvent{Order: order{ID: "abc", Status: "pending"}}
	if err := notify(t.Context(), "123", event, "Reply ORDERS"); err != nil || !strings.Contains(got, "TOTAL: $31.25") || !strings.Contains(got, "Bibilhin ko na ba?") || strings.Contains(got, "BUY") || c.lang != tagalog {
		t.Fatalf("%v, %q", err, got)
	}
	event = orderEvent{Order: order{ID: "other", Status: "pending"}}
	if err := notify(t.Context(), "123", event, "Reply ORDERS"); err != nil || strings.Contains(got, "ORDERS") {
		t.Fatal(got)
	}
	m.replies = []string{says("Oo nga!")}
	c.handle(t.Context(), "ang mahal naman", "1")
	if sent := m.last(); !strings.Contains(sent, "Bibilhin ko na ba?") || strings.Contains(sent, "Pat 1 Main") {
		t.Fatal("model did not learn of the update, or got the address")
	}
}

func TestPlainWordings(t *testing.T) {
	command := regexp.MustCompile(`\b(?:HELP|CART|ORDERS|STATUS|CANCEL|EDIT|YES|NO|MORE|CHOICES|ADDRESS|REMOVE|QTY|SET|OPTIONS|BUY|CHAT)\b`)
	for s := range translations {
		for _, l := range []language{english, tagalog, cebuano} {
			if got := l.plain().text(s); command.MatchString(got) {
				t.Errorf("%q still has a command", got)
			}
		}
	}
	for want, got := range map[string]string{
		"That doesn't work for Name.":    english.plain().format("That doesn't work for %s. Reply OPTIONS %s for help.", "Name", "1"),
		"Your cart is empty.":            english.plain().text("Your cart is empty. Send me an Amazon link to add something.")[:19],
		"Order total SET, reply CANCEL ": english.plain().format("%s", "Order total SET, reply CANCEL "),
		"The full price is ready.":       english.plain().text("The full price is ready. Reply ORDERS to see it."),
		"":                               english.plain().format("To buy it, reply BUY %s", "1234"),
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}

func TestTidy(t *testing.T) {
	for text, want := range map[string]string{
		"**Total:** $5 — nice; right?": "*Total:* $5, nice, right?",
		"# Orders\n- Hat\n- T-shirt":   "Orders\n• Hat\n• T-shirt",
		"Arrives Dec 5–7":              "Arrives Dec 5 to 7",
		"300 - 36 is $264":             "300 − 36 is $264",
		"One\n\nTwo -- three":          "One\n\nTwo, three",
	} {
		if got := tidy(text); got != want {
			t.Errorf("%q became %q", text, got)
		}
	}
}

func TestRejectedHistoryStartsOver(t *testing.T) {
	a, m := newModel(t)
	c := &conversation{agent: a, vault: vault{loaded: true}, token: "member", noticed: true}
	m.replies = []string{`{"choices":[{"message":{"role":"assistant","content":"Woof","reasoning":"because"}}]}`}
	c.handle(t.Context(), "hi", "1")
	m.replies = []string{says("Woof again")}
	c.handle(t.Context(), "hi again", "2")
	if sent := m.last(); !strings.Contains(sent, `"reasoning_content":"because"`) || !strings.Contains(sent, `"reasoning":"because"`) {
		t.Fatal("reasoning not returned")
	}
	calls := 0
	a.client.Transport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		data, _ := io.ReadAll(r.Body)
		if strings.Contains(string(data), "Woof") {
			resp := eventPage("")
			resp.StatusCode = 400
			return resp, nil
		}
		return eventPage(says("Back!")), nil
	})
	if got := c.handle(t.Context(), "still there?", "3"); got != "Back!" || calls != 2 || len(c.history.entries) != 2 {
		t.Fatalf("%q after %d requests", got, calls)
	}
}

func TestPromisesAreKept(t *testing.T) {
	a, m := newModel(t)
	client := newCatalogClient(catalogTransport(func(*http.Request) (*http.Response, error) { return eventPage(twoOrders), nil }))
	c := &conversation{agent: a, vault: vault{loaded: true}, client: client, token: "member", noticed: true}
	m.replies = []string{says("Let me check that, one sec!"), uses("get_orders", `{}`), says("You spent $41.75.")}
	if got := c.handle(t.Context(), "how much did I spend", "1"); got != "You spent $41.75." {
		t.Fatal(got)
	}
	m.replies = []string{says("One sec!"), says("One sec!")}
	if got := c.handle(t.Context(), "and now", "2"); got != "One sec!" {
		t.Fatal("asked for more than one retry")
	}
	m.replies = []string{says("Let me know if you need more!")}
	c.handle(t.Context(), "thanks", "3")
}

func TestModelCannotWriteReviews(t *testing.T) {
	a, m := newModel(t)
	c := &conversation{agent: a, vault: vault{loaded: true}, token: "member", noticed: true}
	for _, fake := range []string{"On it!\n\n**Here's your order:**\n- 3 x Hat\n**TOTAL: $1.00 Canadian**", "On it!\nTOTAL: $1.00", "On it!\n" + shownByApp + "\nHat"} {
		m.replies = []string{says(fake)}
		if got := c.handle(t.Context(), "make it three", "1"); got != "On it!" {
			t.Errorf("%q", got)
		}
	}
}
