package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestHistoryResets(t *testing.T) {
	now := time.Now()
	fill := func(turns int) *history {
		h := &history{task: "hat", last: now}
		for range turns {
			h.record(h.next("message", "state", "options"), "options", shoppingIntent{Action: "cart"})
		}
		return h
	}
	for _, tc := range []struct {
		name  string
		turns int
		task  string
		size  int
		after time.Duration
		kept  bool
	}{
		{"follow-up", 3, "hat", 10, time.Minute, true},
		{"new product", 3, "shirt", 10, time.Minute, false},
		{"break", 3, "hat", 10, maxIdle + time.Second, false},
		{"full", maxTurns, "hat", 10, time.Minute, false},
		{"large", 3, "hat", maxBytes, time.Minute, false},
	} {
		h := fill(tc.turns)
		h.begin(tc.task, tc.size, now.Add(tc.after))
		if got := len(h.turns) > 0; got != tc.kept {
			t.Errorf("%s kept context: %t", tc.name, got)
		}
		if turns := h.next("message", "state", "options"); strings.Contains(turns[len(turns)-1], "Product options") == tc.kept {
			t.Errorf("%s sent the wrong options", tc.name)
		}
	}
}

func TestAgentRequestsAppendOnly(t *testing.T) {
	c := shirtChat(t)
	c.agent = newShoppingAgent("primary", "")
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
