package main

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func trackingDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := initTracking(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func eventPage(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func TestTrackingResumesAfterSendFailure(t *testing.T) {
	ctx := t.Context()
	path := t.TempDir() + "/shopping.db"
	db := trackingDB(t, path)
	members := map[string]string{"111": "one", "222": "", "333": "one"}
	for range 2 {
		if err := watchOrder(ctx, db, "111", "one", "ours"); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.Method != "GET" || r.URL.Path != "/v1/events" || r.Header.Get("Authorization") != "Bearer one" {
			t.Fatal("wrong feed")
		}
		switch r.URL.RawQuery {
		case "after=0":
			return eventPage(`{"events":[
                {"cursor":1,"order":{"id":"other","status":"ordered"}},
                {"cursor":2,"order":{"id":"ours","status":"quoting"}},
                {"cursor":3,"order":{"id":"ours","status":"pending","address":"private","quote":{"id":"secret"}}},
                {"cursor":4,"order":{"id":"ours","status":"shipped"}}
            ]}`), nil
		case "after=3":
			return eventPage(`{"events":[
                {"cursor":4,"order":{"id":"ours","status":"shipped","tracking":[{"status":"out_for_delivery","timing":"tomorrow"}]}},
                {"cursor":5,"order":{"id":"ours","status":"delivered"}}
            ]}`), nil
		default:
			t.Fatal("cursor did not resume from last successful delivery")
			return nil, nil
		}
	}))
	failed := errors.New("network")
	var notices []string
	send := func(_ context.Context, sender string, _ orderEvent, text string) error {
		if sender != "111" || strings.Contains(text, "ours") || strings.Contains(text, "private") || strings.Contains(text, "secret") {
			t.Fatalf("unexpected notice %q", text)
		}
		if calls == 1 && strings.Contains(text, "On its way") {
			return failed
		}
		notices = append(notices, text)
		return nil
	}
	if !errors.Is(pollTracking(ctx, db, client, members, send), failed) {
		t.Fatal("send error lost")
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	db = trackingDB(t, path)
	for range 2 {
		if err := pollTracking(ctx, db, client, members, send); err != nil {
			t.Fatal(err)
		}
	}
	if calls != 2 || len(notices) != 3 || !strings.Contains(notices[0], "Reply ORDERS") || !strings.Contains(notices[1], "*Out for delivery, tomorrow*") || !strings.Contains(notices[2], "Delivered") {
		t.Fatalf("calls %d, notices %q", calls, notices)
	}
}

func TestTrackingIsolatedFeeds(t *testing.T) {
	ctx := t.Context()
	db := trackingDB(t, t.TempDir()+"/shopping.db")
	for _, watch := range [][3]string{{"123", "first", "A"}, {"123", "first", "discarded"}, {"234", "second", "B"}, {"345", "old", "C"}} {
		if err := watchOrder(ctx, db, watch[0], watch[1], watch[2]); err != nil {
			t.Fatal(err)
		}
	}
	if err := unwatchOrder(ctx, db, "123", "first", "discarded"); err != nil {
		t.Fatal(err)
	}
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		switch r.Header.Get("Authorization") {
		case "Bearer first":
			return eventPage(`{"events":[
                {"cursor":1,"order":{"id":"discarded","status":"pending"}},
                {"cursor":2,"order":{"id":"B","status":"delayed"}},
                {"cursor":3,"order":{"id":"A","status":"review"}}
            ]}`), nil
		case "Bearer second":
			return eventPage(`{"events":[{"cursor":0,"order":{"id":"B","status":"shipped"}}]}`), nil
		default:
			t.Fatal("polled with unrelated credentials")
			return nil, nil
		}
	}))
	sent := 0
	members := map[string]string{"123": "first", "234": "second", "345": "new"}
	err := pollTracking(ctx, db, client, members, func(_ context.Context, sender string, _ orderEvent, text string) error {
		sent++
		if sender != "123" || !strings.Contains(text, "don't order it again yet") {
			t.Fatalf("unexpected notice %q", text)
		}
		return nil
	})
	if err == nil || sent != 1 {
		t.Fatal("malformed feed must fail without blocking other members")
	}
}

func TestTrackingSkipsUnrelatedPagesAndRetriesFeed(t *testing.T) {
	ctx := t.Context()
	db := trackingDB(t, t.TempDir()+"/shopping.db")
	members := map[string]string{"123": "token"}
	for _, id := range []string{"A", "B"} {
		if err := watchOrder(ctx, db, "123", "token", id); err != nil {
			t.Fatal(err)
		}
	}
	calls := 0
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return eventPage(`{"events":[{"cursor":1,"order":{"id":"other","status":"pending"}}]}`), nil
		case 2:
			page := eventPage("private")
			page.StatusCode = http.StatusUnauthorized
			return page, nil
		case 3:
			if r.URL.RawQuery != "after=1" {
				t.Fatal("lost cursor on feed failure")
			}
			return eventPage(`{"events":[
				{"cursor":2,"order":{"id":"A","status":"expired"}},
				{"cursor":3,"order":{"id":"B","status":"ordered"}}
			]}`), nil
		case 4:
			if r.URL.RawQuery != "after=3" {
				t.Fatal("lost cursor between orders")
			}
			return eventPage(`{"events":[{"cursor":4,"order":{"id":"B","status":"cancelled"}}]}`), nil
		default:
			t.Fatal("polled after all orders were closed")
			return nil, nil
		}
	}))
	var messages []string
	for i := range 5 {
		err := pollTracking(ctx, db, client, members, func(_ context.Context, _ string, _ orderEvent, text string) error {
			messages = append(messages, text)
			return nil
		})
		if (err != nil) != (i == 1) {
			t.Fatalf("poll %d returned %v", i, err)
		}
	}
	if len(messages) != 3 || !strings.Contains(messages[0], "Nothing was bought") || !strings.Contains(messages[1], "Ordered") || !strings.Contains(messages[2], "Cancelled") {
		t.Fatalf("unexpected messages %q", messages)
	}
}

func TestAutomaticReviewRequiresSuccessfulDelivery(t *testing.T) {
	ctx := t.Context()
	db := trackingDB(t, ":memory:")
	if err := watchOrder(ctx, db, "123", "one", "abc"); err != nil {
		t.Fatal(err)
	}
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/events":
			return eventPage(`{"events":[{"cursor":1,"order":{"id":"abc","status":"pending"}}]}`), nil
		case "/v1/orders/abc":
			return eventPage(pendingQuote("ABCDEFGH123", time.Minute)), nil
		case "/v1/capabilities":
			return eventPage(liveCaps), nil
		default:
			t.Fatal("unexpected request")
		}
		return nil, nil
	}))
	chat := &conversation{sender: "123", token: "one", active: "abc", client: client, db: db}
	fail := true
	notify := orderNotifications(map[string]*conversation{"123": chat}, func(_ context.Context, sender, text string) error {
		if sender != "123" || !strings.Contains(text, "BUY "+code("ABCDEFGH123")) || !strings.Contains(text, "TOTAL: $31.25") {
			t.Fatalf("wrong review %q", text)
		}
		if fail {
			return errors.New("delivery failed")
		}
		return nil
	})
	poll := func() error { return pollTracking(ctx, db, client, map[string]string{"123": "one"}, notify) }
	if poll() == nil || !strings.Contains(chat.handle(ctx, "buy "+code("ABCDEFGH123"), "retry"), "show you the order first") {
		t.Fatal("failed delivery enabled confirmation")
	}
	fail = false
	if err := poll(); err != nil || chat.reviewed == nil {
		t.Fatal("missing review after retry")
	}
}
