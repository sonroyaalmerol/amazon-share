package main

import (
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestPrivateMessages(t *testing.T) {
	cfg := config{Members: map[string]string{"123": "one", "456": "two"}}
	start := time.Unix(100, 0)
	sender := types.NewJID("123", types.MessengerServer)
	event := events.FBMessage{Message: message("ping")}
	event.Info.Chat = sender
	event.Info.Sender = sender
	event.Info.Sender.Device = 7
	event.Info.Timestamp = start.Add(time.Second)
	event.Info.ID = "test"
	req, ok := cfg.incoming(&event, start)
	if !ok || req.to != sender || req.token != "one" || new(conversation).handle(t.Context(), req.text, req.id) != "pong" {
		t.Fatal("expected private reply")
	}
	for name, change := range map[string]func(*events.FBMessage){
		"group":          func(e *events.FBMessage) { e.Info.IsGroup = true },
		"echo":           func(e *events.FBMessage) { e.Info.IsFromMe = true },
		"old":            func(e *events.FBMessage) { e.Info.Timestamp = start.Add(-time.Second) },
		"another member": func(e *events.FBMessage) { e.Info.Chat.User = "456" },
		"stranger":       func(e *events.FBMessage) { e.Info.Chat.User = "789"; e.Info.Sender.User = "789" },
		"other network":  func(e *events.FBMessage) { e.Info.Chat.Server = "other"; e.Info.Sender.Server = "other" },
		"no text":        func(e *events.FBMessage) { e.Message = nil },
		"missing ID":     func(e *events.FBMessage) { e.Info.ID = "" },
	} {
		e := event
		change(&e)
		if _, ok := cfg.incoming(&e, start); ok {
			t.Error(name)
		}
	}
}

func TestConfig(t *testing.T) {
	const start = `{"cookies":{"c_user":"123","xs":"secret","datr":"secret"},"members":`
	for _, members := range []string{`{}`, `{"123":""}`, `{"012":""}`, `{"guest":"secret"}`, `{"234":"secret","345":"secret"}`, `{"234":"secret "}`, `{"234":""},"extra":true`} {
		if _, err := readConfig(strings.NewReader(start + members + "}")); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unsafe config accepted or leaked")
		}
	}
	cfg, err := readConfig(strings.NewReader(start + `{"234":"","345":"","456":"one","567":"two"}}`))
	if err != nil || len(cfg.Members) != 4 {
		t.Fatal("expected trial mode")
	}
}

func TestDeviceStore(t *testing.T) {
	db, err := sqlstore.New(t.Context(), "sqlite3", "file:"+t.TempDir()+"/device.db?_foreign_keys=on", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	device, err := db.GetFirstDevice(t.Context())
	if err != nil || device.ID != nil {
		t.Fatal("expected new device")
	}
}
