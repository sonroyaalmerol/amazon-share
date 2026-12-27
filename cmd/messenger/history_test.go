package main

import (
	"strings"
	"testing"
	"time"
)

func TestHistoryForgetsWholeTurns(t *testing.T) {
	now := time.Now()
	h := &history{last: now}
	for range 30 {
		h.add("user", chatMessage("user", strings.Repeat("a", 2000)))
		h.add("assistant", chatMessage("assistant", ""))
		h.add("tool", chatMessage("tool", strings.Repeat("b", 3000)))
		h.say("done", modelReply{})
	}
	h.begin(now.Add(time.Hour))
	if h.size() > maxBytes/2 || h.size() < maxBytes/4 || h.entries[0].role != "user" {
		t.Fatalf("kept %d bytes from a %s message", h.size(), h.entries[0].role)
	}
	kept := len(h.entries)
	h.begin(now.Add(2 * time.Hour))
	if len(h.entries) != kept {
		t.Fatal("short conversation trimmed")
	}
	h.begin(now.Add(3*time.Hour + maxIdle))
	if len(h.entries) != 0 || h.said != "" {
		t.Fatal("kept after a long break")
	}
}

func TestOnlyMentionedProductsCount(t *testing.T) {
	h := &history{}
	h.add("user", chatMessage("user", "look at b012345678"))
	h.add("tool", chatMessage("tool", "Hat, ASIN B012345679"))
	h.say("How about B099999999?", modelReply{})
	for asin, want := range map[string]bool{"B012345678": true, "B012345679": true, "B099999999": false} {
		if h.mentions(asin) != want {
			t.Errorf("%s mentioned: %t", asin, !want)
		}
	}
}
