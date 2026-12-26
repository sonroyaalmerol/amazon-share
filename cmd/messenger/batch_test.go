package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/types"
)

func lookedUp(asin, rest string) exchange {
	return exchange{"/products/options", `{"asin":"` + asin + `"}`, `{"asin":"` + asin + `",` + rest + `}`}
}

const (
	hatLink  = "https://amazon.ca/dp/B012345671"
	sockLink = "https://amazon.ca/dp/B012345672"
	mugLink  = "https://amazon.ca/dp/B012345673"
	noOrders = `{"orders":[]}`
)

var (
	hat  = lookedUp("B012345671", `"title":"Hat","price":"$9.99","ready":true`)
	sock = lookedUp("B012345672", `"title":"Sock","ready":true`)
	mug  = lookedUp("B012345673", `"title":"Mug","ready":true`)
)

func TestSeveralLinksAtOnce(t *testing.T) {
	send := script(t, hat, sock, mug,
		exchange{"/orders", "", noOrders},
		exchange{"/capabilities", "", preview},
		exchange{"/orders", `{"items":[{"asin":"B012345671","quantity":2},{"asin":"B012345673","quantity":1}],"address":"Pat 1 Main"}`, quotingJSON},
	)
	send("get me these\n"+hatLink+"\n"+sockLink+" "+mugLink+" "+hatLink, "1. Hat · $9.99\n2. Sock\n3. Mug\n", "like 2 1 1")
	send("2 1", "one number for each of the 3 items")
	send("2 0 11", "Mug: I can only get 1 to 10")
	send("2, 0 and 1", "• 2 × Hat\n• 1 × Mug\n\nWhere should I send it?")
	send("Pat 1 Main", "check the total")
}

func TestOneNumberCountsForAll(t *testing.T) {
	for _, tc := range []struct{ reply, want string }{
		{"1", "• 1 × Hat\n• 1 × Sock"}, {"yes", "• 1 × Hat\n• 1 × Sock"}, {"tig-isa lang", "• 1 × Hat\n• 1 × Sock"},
		{"tag duha", "• 2 × Hat\n• 2 × Sock"}, {"2 each please", "• 2 × Hat\n• 2 × Sock"}, {"add 3 1", "• 3 × Hat\n• 1 × Sock"},
	} {
		send := script(t, hat, sock, exchange{"/orders", "", noOrders})
		send(hatLink+" "+sockLink, "How many of each?")
		send(tc.reply, tc.want)
	}
}

func TestSkippingAllListedProducts(t *testing.T) {
	for _, reply := range []string{"no", "0", "0 0"} {
		send := script(t, hat, sock)
		send(hatLink+" "+sockLink, "How many of each?")
		send(reply, "won't add those")
		send("cart", "empty")
	}
}

func TestLinksSentBeforeAnswering(t *testing.T) {
	send := script(t, hat, sock, mug, exchange{"/orders", "", noOrders})
	send(hatLink, "How many do you want?")
	send(sockLink, "1. Hat", "2. Sock")
	send(mugLink, "1. Hat", "2. Sock", "3. Mug")
	send("checkout", "How many of each?")
	send("1 1 1", "• 1 × Mug", "Where should I send it?")
}

func TestOneBadLinkDoesNotStopTheRest(t *testing.T) {
	missing := exchange{"/products/options", `{"asin":"B012345672"}`, `{}`}
	send := script(t, hat, missing, missing,
		lookedUp("B012345673", `"title":"Mug","unsupported":"add-on"`), exchange{"/orders", "", noOrders})
	send(hatLink+" "+sockLink+" "+mugLink, "can't order this one for you: Mug", "number 2", "Hat\nIt's $9.99", "How many do you want?")
	send("1", "1 × Hat")
}

func TestChoicesForOneListedProduct(t *testing.T) {
	const variants = `"title":"Shirt","ready":true,"variants":{"B012345674":{"color":"Black"},"B012345675":{"color":"Red"}}`
	send := script(t, hat, lookedUp("B012345674", variants), sock,
		exchange{"/products/options", `{"asin":"B012345675","variant":{"color":"Red"}}`, `{"asin":"B012345675",` + variants + `}`},
		exchange{"/orders", "", noOrders}, exchange{"/orders", "", noOrders})
	send(hatLink+" https://amazon.ca/dp/B012345674 "+sockLink, "2. Shirt (Black)", "CHOICES 2")
	send("choices 1", "Which item?")
	send("choices 2", "1. Black\n2. Red")
	send("2", "Selected: Red")
	send("3", "Got it, 3 × Shirt (Red)", "1. Hat · $9.99\n2. Sock")
	send("1", "• 1 × Hat\n• 1 × Sock", "Where should I send it?")
	send("cart", "1. 3 × Shirt (Red)\n2. 1 × Hat\n3. 1 × Sock")
}

func TestPersonalizedProductComesAfterTheRest(t *testing.T) {
	send := script(t, lookedUp("B012345673", `"title":"Mug","customizable":true`), hat, sock)
	send(mugLink+" "+hatLink+" "+sockLink, "1. Hat", "2. Sock", "How many of each?")
	send("1", "• 1 × Hat\n• 1 × Sock", "Mug", "ACCEPT TERMS")
}

func TestAddingSeveralToAnOrderUnderReview(t *testing.T) {
	caps := exchange{"/capabilities", "", preview}
	pending := exchange{"/orders/abc", "", pendingQuote("abcdefghij", time.Minute)}
	send := script(t, pending, caps, hat, sock, pending, caps,
		exchange{"/orders/abc/selection", `{"quote":"abcdefghij","items":[{"asin":"B012345678","quantity":2},{"asin":"B012345679","quantity":1},{"asin":"B012345671","quantity":1},{"asin":"B012345672","quantity":1}],"address":"Pat 1 Main"}`, quotingJSON})
	send("status abc", "TOTAL")
	send(hatLink+" "+sockLink, "How many of each?")
	send("1", "• 1 × Sock", "check the total")
}

func TestTooManyProducts(t *testing.T) {
	c := conversation{token: "member", step: askEach}
	for _, asin := range []string{"B000000001", "B000000002"} {
		c.queue = append(c.queue, productSelection{Item: item{ASIN: asin}, Product: product{ASIN: asin, Title: asin, Ready: true}})
	}
	for i := range 9 {
		c.draft.Items = append(c.draft.Items, line{item{ASIN: "B10000000" + string(rune('0'+i))}, 1})
	}
	if got := c.handle(t.Context(), "1", "id"); !strings.Contains(got, "full") || len(c.draft.Items) != 9 || len(c.queue) != 2 {
		t.Fatalf("%q with %d items", got, len(c.draft.Items))
	}
	c.addresses, c.draft.Address = nil, "Pat 1 Main"
	if got := c.handle(t.Context(), "1 0", "id"); !strings.Contains(got, "B000000001") || len(c.draft.Items) != 10 {
		t.Fatalf("%q with %d items", got, len(c.draft.Items))
	}
}

func TestModelAnswersForSeveralProducts(t *testing.T) {
	args := `{"action":"each","argument":"2 1","say":"Nice picks!"}`
	a := newShoppingAgent("primary", "")
	a.client.Transport = catalogTransport(func(*http.Request) (*http.Response, error) {
		return toolReply(toolCall("amazon_share", args)), nil
	})
	c := conversation{agent: a, token: "member", noticed: true, step: askEach, draft: selection{Address: "Pat 1 Main"}}
	for _, title := range []string{"Hat", "Sock"} {
		c.queue = append(c.queue, productSelection{Item: item{ASIN: "B0" + title}, Product: product{ASIN: "B0" + title, Title: title, Ready: true}})
	}
	if state := c.state(); !strings.Contains(state, `1. "Hat" 2. "Sock"`) {
		t.Fatal(state)
	}
	if got := c.handle(t.Context(), "a pair of hats and a single sock", "id"); !strings.Contains(got, "• 2 × Hat\n• 1 × Sock") {
		t.Fatal(got)
	}
	if got := c.handle(t.Context(), "a pair of hats and a single sock", "id"); len(c.draft.Items) != 2 || c.draft.Items[0].Quantity != 2 {
		t.Fatalf("%q changed the cart to %+v", got, c.draft.Items)
	}
}

func TestInboxJoinsLinks(t *testing.T) {
	pat, kim := types.NewJID("1", types.MessengerServer), types.NewJID("2", types.MessengerServer)
	queue := make(chan request, 16)
	for i, m := range []struct {
		to   types.JID
		text string
	}{{pat, hatLink}, {kim, "hi"}, {pat, "this too " + sockLink}, {pat, "BUY 1234"}, {pat, mugLink}, {kim, "address " + mugLink}} {
		queue <- request{to: m.to, text: m.text, id: string(rune('a' + i))}
	}
	queue <- request{to: pat, text: hatLink, id: "a"}
	var b inbox
	b.drain(queue)
	for _, want := range []string{hatLink + "\nthis too " + sockLink, "hi", "BUY 1234", mugLink, "address " + mugLink} {
		if req, ok := b.next(); !ok || req.text != want {
			t.Fatalf("got %q, want %q", req.text, want)
		}
	}
	if _, ok := b.next(); ok {
		t.Fatal("repeated a message")
	}
}
