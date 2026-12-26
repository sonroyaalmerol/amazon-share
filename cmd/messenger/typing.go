package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"go.mau.fi/whatsmeow/types"
)

type typingClient interface {
	SendChatPresence(context.Context, types.JID, types.ChatPresence, types.ChatPresenceMedia) error
}

func withTyping(ctx context.Context, client typingClient, to types.JID, work func()) {
	ctx, stop := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		timer := time.NewTimer(200 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		send := func(parent context.Context, state types.ChatPresence) {
			call, cancel := context.WithTimeout(parent, time.Second)
			defer cancel()
			if err := client.SendChatPresence(call, to, state, types.ChatPresenceMediaText); err != nil && parent.Err() == nil {
				fmt.Fprintln(os.Stderr, "Messenger typing update failed.")
			}
		}
		defer send(context.WithoutCancel(ctx), types.ChatPresencePaused)
		for ctx.Err() == nil {
			send(ctx, types.ChatPresenceComposing)
			timer.Reset(4 * time.Second)
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
		}
	}()
	defer func() {
		stop()
		<-done
	}()
	work()
}
