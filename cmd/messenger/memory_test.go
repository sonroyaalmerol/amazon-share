package main

import (
	"strings"
	"testing"
)

func TestRecallAfterReset(t *testing.T) {
	c := shirtChat(t)
	c.db, c.sender = trackingDB(t, ":memory:"), "123"
	a, m := newModel(t)
	c.agent = a
	m.replies = []string{
		uses("choose_option", `{"choices":["Black"],"quantity":1}`), says("Got it."),
		uses("set_address", `{"address":"12 Secret Street"}`), says("Okay."),
	}
	if got := c.handle(t.Context(), "the black one please", "id"); !strings.HasSuffix(got, "i-off ang AI.") {
		t.Fatalf("no AI notice: %q", got)
	}
	c.handle(t.Context(), "send it to 12 Secret Street", "id")
	c.product, c.history = productSelection{lang: c.lang}, history{}
	m.replies = []string{uses("search_notes", `{"search":"shirt black"}`), uses("look_up_products", `{"products":["B000000001"]}`), says("Kini?")}
	if got := c.handle(t.Context(), "katong itom nga shirt ganina", "id"); got != "Kini?" || c.product.Item.ASIN != "B000000001" {
		t.Fatalf("recalled product not opened: %q", got)
	}
	if sent := m.last(); !strings.Contains(sent, "Put 1 in the cart: Shirt (Black, Large), ASIN B000000001") || strings.Contains(sent, "send it to 12 Secret") {
		t.Fatalf("notes gave %q", sent)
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
