package main

import (
	"encoding/json"
	"slices"
	"strings"
	"time"
)

const (
	maxBytes = 96 << 10
	maxIdle  = 12 * time.Hour
)

type entry struct {
	role string
	raw  json.RawMessage
}

// history is the conversation the model sees, including what Rem said and every
// tool result, so members can refer back to anything. It grows only at the end
// to keep the prompt cache valid.
type history struct {
	entries []entry
	said    string
	last    time.Time
}

// begin forgets the conversation after a long break and drops the oldest half
// when it is full. A kept conversation always starts at a member's message, so
// no tool result loses its call.
func (h *history) begin(now time.Time) {
	if now.Sub(h.last) > maxIdle {
		*h = history{}
	}
	h.last = now
	size := h.size()
	if size <= maxBytes {
		return
	}
	for i, e := range h.entries {
		if e.role == "user" && size <= maxBytes/2 {
			h.entries = slices.Clone(h.entries[i:])
			return
		}
		size -= len(e.raw)
	}
	h.entries = nil
}

func (h *history) size() int {
	size := 0
	for _, e := range h.entries {
		size += len(e.raw)
	}
	return size
}

func (h *history) add(role string, raw json.RawMessage) {
	h.entries = append(h.entries, entry{role, raw})
}

// say records what the member got to read, with the answer it came from.
func (h *history) say(text string, answer modelReply) {
	h.said, h.last = text, time.Now()
	h.add("assistant", modelReply{ReasoningContent: answer.ReasoningContent, Reasoning: answer.Reasoning}.message(text))
}

func (h *history) messages() []json.RawMessage {
	messages := []json.RawMessage{chatMessage("system", instructions)}
	for _, e := range h.entries {
		messages = append(messages, e.raw)
	}
	return messages
}

// mentions reports whether a code or link came from the member or a tool. The
// model's own words do not count, so it cannot make up products.
func (h *history) mentions(text string) bool {
	text = strings.ToUpper(text)
	return slices.ContainsFunc(h.entries, func(e entry) bool {
		return e.role != "assistant" && strings.Contains(strings.ToUpper(string(e.raw)), text)
	})
}
