package main

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestRecallAfterReset(t *testing.T) {
	c := shirtChat(t)
	c.db, c.sender = trackingDB(t, ":memory:"), "123"
	c.agent = newShoppingAgent("primary", "")
	calls := []string{}
	c.agent.client.Transport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		data, _ := io.ReadAll(r.Body)
		calls = append(calls, string(data))
		switch len(calls) {
		case 1:
			return toolReply(toolCall("amazon_share", `{"action":"recall","argument":"shirt black"}`)), nil
		case 2:
			return toolReply(toolCall("amazon_share", `{"action":"asin","argument":"B000000001"}`)), nil
		}
		return toolReply(toolCall("amazon_share", `{"action":"recall","argument":""}`)), nil
	})
	c.handle(t.Context(), "1 black", "id")
	c.handle(t.Context(), "address 12 Secret Street", "id")
	c.product = productSelection{lang: c.lang}
	c.step = ""

	got := c.handle(t.Context(), "katong itom nga shirt ganina", "id")
	if len(calls) != 2 || !strings.Contains(calls[1], "Put 1 in the cart: Shirt (Black, Large), ASIN B000000001") || strings.Contains(calls[1], "Secret") {
		t.Fatalf("recall sent %q", calls)
	}
	if c.product.Item.ASIN != "B000000001" || !strings.Contains(got, "CHAT OFF") {
		t.Fatalf("recalled product not shown: %q", got)
	}
	if got = c.handle(t.Context(), "unsa to siya bitaw", "id"); len(calls) != 4 || strings.Contains(got, "CHAT OFF") {
		t.Fatalf("%d calls returned %q", len(calls), got)
	}

	other := conversation{db: c.db, sender: "456", token: "other", agent: c.agent}
	if got := other.recall(t.Context(), "shirt"); got != "Nothing found." {
		t.Fatalf("memory leaked: %q", got)
	}
	for range memoryRows + 5 {
		c.remember(t.Context(), "note")
	}
	var rows int
	if err := c.db.QueryRow("SELECT count(*) FROM memories").Scan(&rows); err != nil || rows != memoryRows {
		t.Fatalf("%d memories, %v", rows, err)
	}
	c.handle(t.Context(), "chat off", "id")
	c.handle(t.Context(), "https://www.amazon.ca/dp/B000000005", "id")
	if err := c.db.QueryRow("SELECT count(*) FROM memories").Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d memories after chat off, %v", rows, err)
	}
	restarted := conversation{db: c.db, sender: "123", token: "member"}
	if err := restarted.loadChat(t.Context()); err != nil || !restarted.chatOff {
		t.Fatal("chat setting lost across restart")
	}
}

func TestModelCannotInventProducts(t *testing.T) {
	c := shirtChat(t)
	c.agent = newShoppingAgent("primary", "")
	c.agent.client.Transport = catalogTransport(func(*http.Request) (*http.Response, error) {
		return toolReply(toolCall("amazon_share", `{"action":"asin","argument":"B099999999"}`)), nil
	})
	for range 2 {
		c.handle(t.Context(), "show me something nice", "id")
		if c.product.Item.ASIN != "B000000005" {
			t.Fatal("followed a code no member sent")
		}
	}
}
