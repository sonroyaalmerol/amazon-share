package main

import (
	"cmp"
	"encoding/json"
	"fmt"
)

const (
	maxTurns  = 12
	keptTurns = 4
	maxBytes  = 24 << 10
)

// history holds the free-form requests of one chat. It only grows at the end so
// providers can reuse their prompt cache. When full it drops to the latest few
// turns at once, because trimming on every request would defeat that cache.
type history struct {
	turns   []string
	options string
	action  string
}

// next returns the turns to send, ending with the new request.
func (h *history) next(input, state, options string) []string {
	size := len(input) + len(state) + len(options)
	for _, turn := range h.turns {
		size += len(turn)
	}
	if len(h.turns) >= maxTurns || size > maxBytes && len(h.turns) > 0 {
		if size > maxBytes {
			h.turns = nil
		} else {
			h.turns = append([]string(nil), h.turns[len(h.turns)-keptTurns:]...)
		}
		h.options = ""
	}
	turn := state + "\nMessage: " + input
	if h.action != "" {
		turn = "Your previous action: " + h.action + "\n" + turn
	}
	if options != h.options {
		turn = "Product options: " + options + "\n" + turn
	}
	return append(h.turns[:len(h.turns):len(h.turns)], turn)
}

// record keeps a request the provider answered.
func (h *history) record(turns []string, options string, intent shoppingIntent) {
	h.turns, h.options = turns, options
	h.action = "none"
	if intent.Action != "" && len(intent.Argument) <= 512 {
		h.action = fmt.Sprintf("%.32s %q", intent.Action, intent.Argument)
	}
}

func (c *conversation) state() string {
	selected, err := json.Marshal(c.product.Item.Variant)
	if err != nil {
		selected = nil
	}
	return fmt.Sprintf("State: Product selected: %t. Selected options: %s. Cart lines: %d. Address set: %t. Reviewing quote: %t. Current question: %s.",
		c.product.Item.ASIN != "", selected, len(c.draft.Items), c.draft.Address != "", c.reviewed != nil, cmp.Or(string(c.step), "none"))
}
