package main

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"go.mau.fi/whatsmeow/types"
)

type typingRecorder struct {
	t      *testing.T
	to     types.JID
	states []types.ChatPresence
	first  time.Time
	fail   bool
}

func (r *typingRecorder) SendChatPresence(ctx context.Context, to types.JID, state types.ChatPresence, media types.ChatPresenceMedia) error {
	if to != r.to || media != types.ChatPresenceMediaText || ctx.Err() != nil {
		r.t.Error("wrong chat, media or cancelled typing request")
	}
	if r.first.IsZero() {
		r.first = time.Now()
	}
	r.states = append(r.states, state)
	if r.fail {
		<-ctx.Done()
		return errors.New("offline")
	}
	return nil
}

func TestTypingLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &typingRecorder{t: t, to: types.NewJID("123", types.MessengerServer)}
		withTyping(t.Context(), r, r.to, func() {})
		if len(r.states) != 0 {
			t.Fatal("instant work flashed typing")
		}
		start := time.Now()
		withTyping(t.Context(), r, r.to, func() { <-time.After(4500 * time.Millisecond) })
		if elapsed := r.first.Sub(start); elapsed < 0 || elapsed > 500*time.Millisecond {
			t.Fatalf("first typing update took %s", elapsed)
		}
		if !slices.Equal(r.states, []types.ChatPresence{types.ChatPresenceComposing, types.ChatPresenceComposing, types.ChatPresencePaused}) {
			t.Fatal(r.states)
		}
	})
}

func TestTypingCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &typingRecorder{t: t, to: types.NewJID("123", types.MessengerServer)}
		ctx, cancel := context.WithCancel(t.Context())
		withTyping(ctx, r, r.to, func() {
			<-time.After(time.Second)
			cancel()
			synctest.Wait()
			if !slices.Equal(r.states, []types.ChatPresence{types.ChatPresenceComposing, types.ChatPresencePaused}) {
				t.Fatal(r.states)
			}
		})
		if len(r.states) != 2 {
			t.Fatal(r.states)
		}
	})
}

func TestTypingTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &typingRecorder{t: t, to: types.NewJID("123", types.MessengerServer), fail: true}
		start := time.Now()
		withTyping(t.Context(), r, r.to, func() {
			<-time.After(500 * time.Millisecond)
			if time.Since(start) > time.Second {
				t.Fatal("presence blocked work")
			}
		})
		if time.Since(start) > 2*time.Second || !slices.Equal(r.states, []types.ChatPresence{types.ChatPresenceComposing, types.ChatPresencePaused}) {
			t.Fatalf("unbounded cleanup or missing pause: %v", r.states)
		}
	})
}
