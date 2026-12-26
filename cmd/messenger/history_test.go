package main

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestHistoryKeepsStablePrefix(t *testing.T) {
	var h history
	var previous []string
	resets := 0
	for i := range 40 {
		turns := h.next("message", "state", "options")
		if len(turns) > maxTurns {
			t.Fatal("history is unbounded")
		}
		if i > 0 && !slices.Equal(turns[:len(turns)-1], previous) {
			resets++
			if !strings.HasPrefix(turns[len(turns)-1], "Product options: ") {
				t.Fatal("options lost after trimming")
			}
		}
		h.record(turns, "options", shoppingIntent{"cart", ""})
		previous = turns
	}
	if resets == 0 || resets > 5 {
		t.Fatalf("prefix changed %d times", resets)
	}
	large := strings.Repeat("x", maxBytes)
	h.record(h.next("message", "state", large), large, shoppingIntent{})
	if turns := h.next("message", "state", "small"); len(turns) != 1 || !strings.Contains(turns[0], "small") {
		t.Fatal("large history kept")
	}
}

func TestAgentRequestsAppendOnly(t *testing.T) {
	c := shirtChat(t)
	c.agent = newShoppingAgent("primary", "")
	c.chatUntil = time.Now().Add(time.Minute)
	var requests [][]json.RawMessage
	c.agent.client.Transport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		data, _ := io.ReadAll(r.Body)
		var body struct{ Messages []json.RawMessage }
		if json.Unmarshal(data, &body) != nil {
			t.Fatal("invalid request")
		}
		requests = append(requests, body.Messages)
		return toolReply(toolCall("amazon_share", `{"action":"pick","argument":"0 Black"}`)), nil
	})
	for _, text := range []string{"kanang itom bitaw", "ang gamay unta", "kana gyud"} {
		c.handle(t.Context(), text, "id")
	}
	if len(requests) != 3 {
		t.Fatalf("%d requests", len(requests))
	}
	for i := 1; i < len(requests); i++ {
		before, after := requests[i-1], requests[i]
		if len(after) != len(before)+1 {
			t.Fatal("turn not appended")
		}
		for j := range before {
			if string(before[j]) != string(after[j]) {
				t.Fatalf("message %d changed", j)
			}
		}
		if strings.Contains(string(after[len(after)-1]), "Product options") {
			t.Fatal("unchanged options sent again")
		}
	}
	c.handle(t.Context(), "chat off", "id")
	if len(c.history.turns) != 0 {
		t.Fatal("history kept after chat off")
	}
}
