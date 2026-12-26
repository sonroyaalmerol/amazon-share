package main

import (
	"cmp"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"time"
)

const (
	maxTurns = 12
	maxBytes = 24 << 10
	maxIdle  = 30 * time.Minute
)

// history is the model's working context for one task. It only grows at the end
// so the prompt cache stays valid. It is cleared completely when the task
// changes, after a break or when full. Older details come back through recall.
type history struct {
	turns   []string
	known   string
	options string
	action  string
	task    string
	last    time.Time
}

// begin clears the context when the new request belongs to a different task.
func (h *history) begin(task string, size int, now time.Time) {
	for _, turn := range h.turns {
		size += len(turn)
	}
	if h.task != task || now.Sub(h.last) > maxIdle || len(h.turns) >= maxTurns || size > maxBytes {
		*h = history{task: task}
	}
	h.last = now
}

// next returns the turns to send, ending with the new request.
func (h *history) next(input, state, options string) []string {
	turn := state + "\nMessage: " + input
	if h.action != "" {
		turn = "Your previous action: " + h.action + "\n" + turn
	}
	if len(h.turns) == 0 {
		turn = "New context.\n" + turn
	}
	if options != h.options {
		turn = "Product options: " + options + "\n" + turn
	}
	return h.append(turn)
}

func (h *history) recalled(input, notes string) []string {
	return h.append("Your previous action: " + h.action + "\nMemory, newest first:\n" + notes + "\nNow act on this message without another recall: " + input)
}

func (h *history) append(turn string) []string {
	return append(h.turns[:len(h.turns):len(h.turns)], turn)
}

// record keeps a request the model answered.
func (h *history) record(turns []string, options string, intent shoppingIntent) {
	h.turns, h.options = turns, options
	h.action = "none"
	if intent.Action != "" && len(intent.Argument) <= 512 {
		h.action = fmt.Sprintf("%.32s %q", intent.Action, intent.Argument)
		if intent.Say != "" {
			h.action += fmt.Sprintf(". You said: %q", intent.Say)
		}
	}
}

// task identifies the product and order being discussed. Variants of one
// product share a task.
func (c *conversation) task() string {
	family := c.product.Item.ASIN
	if ids := slices.Sorted(maps.Keys(c.product.Product.Variants)); len(ids) > 0 {
		family = ids[0]
	}
	return family + " " + c.active
}

func (c *conversation) state() string {
	selected, err := json.Marshal(c.product.Item.Variant)
	if err != nil {
		selected = nil
	}
	return fmt.Sprintf("State: Product selected: %t. Selected options: %s. Cart lines: %d. Address set: %t. Reviewing quote: %t. Current question: %s. Reply language: %s.%s",
		c.product.Item.ASIN != "", selected, len(c.draft.Items), c.draft.Address != "", c.reviewed != nil, cmp.Or(string(c.step), "none"), c.lang.name(), c.waitingProducts())
}
