package main

import "strings"

// inbox holds received messages so links sent one after another get one reply.
type inbox struct {
	held   []request
	recent [128]string
	index  int
}

func (b *inbox) add(req request) {
	key := req.to.User + ":" + req.id
	for _, seen := range b.recent {
		if seen == key {
			return
		}
	}
	b.recent[b.index] = key
	b.index = (b.index + 1) % len(b.recent)
	b.held = append(b.held, req)
}

// drain takes everything already received without waiting.
func (b *inbox) drain(queue <-chan request) {
	for {
		select {
		case req := <-queue:
			b.add(req)
		default:
			return
		}
	}
}

// next returns the oldest message, joined with the product links the same
// member sent right after it. Any other message in between ends the joining.
func (b *inbox) next() (request, bool) {
	if len(b.held) == 0 {
		return request{}, false
	}
	req := b.held[0]
	b.held = b.held[1:]
	if !sharesLink(req.text) {
		return req, true
	}
	var rest []request
	joining := true
	for _, other := range b.held {
		if other.to != req.to {
			rest = append(rest, other)
			continue
		}
		joining = joining && sharesLink(other.text)
		if joining {
			req.text += "\n" + other.text
		} else {
			rest = append(rest, other)
		}
	}
	b.held = rest
	return req, true
}

func sharesLink(text string) bool {
	words := strings.Fields(text)
	if len(words) == 0 || privateCommand(words[0]) || strings.EqualFold(words[0], "ask") {
		return false
	}
	for _, word := range words {
		if amazonLink(word) {
			return true
		}
	}
	return false
}
