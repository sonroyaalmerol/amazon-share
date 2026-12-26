package main

import (
	"context"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestLanguageSignals(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  language
	}{
		{"Pila ni, Rem? https://a.co/d/abcd", cebuano},
		{"ask pwede i-add ni sa akong cart?", cebuano},
		{"Asa na akong order?", cebuano},
		{"Magkano po ito? https://a.co/d/abcd", tagalog},
		{"paki-add two nito please", tagalog},
		{"What is in my cart?", english},
		{"address 1 English Bay", ""}, {"add 2", ""}, {"https://a.co/d/saan", ""}, {"confirm ABCDEFGH", ""},
	} {
		if got := detectLanguage(tc.input, ""); got != tc.want {
			t.Errorf("%q detected as %q", tc.input, got)
		}
	}
}

func TestLanguageKeepsConversation(t *testing.T) {
	for _, tc := range []struct {
		current language
		input   string
		want    language
	}{
		{cebuano, "Kumusta", cebuano},
		{cebuano, "Salamat, Rem", cebuano},
		{"", "Kumusta", tagalog},
		{"", "gusto ko ani", cebuano},
		{cebuano, "gusto ko nito", tagalog},
		{cebuano, "thanks", ""},
		{tagalog, "Check out this product! https://a.co/d/abcd", ""},
		{"", "Check out this product! https://a.co/d/abcd", english},
		{cebuano, "what is in my cart", english},
		{"", "status sa akong order?", cebuano},
		{"", "status saan", ""},
		{"", "address: 1 the English Bay", ""},
	} {
		if got := detectLanguage(tc.input, tc.current); got != tc.want {
			t.Errorf("%q after %q detected as %q", tc.input, tc.current, got)
		}
	}
}

func TestRemLanguagePerSender(t *testing.T) {
	db := trackingDB(t, ":memory:")
	c := conversation{db: db, sender: "123", token: "member"}
	send := func(text string) string { return c.handle(t.Context(), text, "message") }
	for _, tc := range []struct{ input, want string }{
		{"hello", "I'm Rem"}, {"maayong buntag Rem", "Ako si Rem, inyong"}, {"cart", "Walay"}, {"language Tagalog", "Tagalog"}, {"help", "mga pagpipilian"}, {"hello", "Ako si Rem, ang"},
	} {
		if got := send(tc.input); !strings.Contains(got, tc.want) {
			t.Fatalf("%q returned %q", tc.input, got)
		}
	}
	other := conversation{db: db, sender: "456", token: "other"}
	if err := other.loadLanguage(t.Context()); err != nil || !strings.Contains(other.cart(), "empty") {
		t.Fatal("language leaked across senders")
	}
	c = conversation{db: db, sender: "123", token: "member"}
	if err := c.loadLanguage(t.Context()); err != nil || !c.fixed || c.lang != tagalog {
		t.Fatal("language lost across restart")
	}
	send("language auto")
	if got := send("Kinsa ka?"); !strings.Contains(got, "inyong") {
		t.Fatal(got)
	}
	if err := watchOrder(t.Context(), db, "123", "member", "abc"); err != nil {
		t.Fatal(err)
	}
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		return eventPage(`{"events":[{"cursor":1,"order":{"id":"abc","status":"out_for_delivery"}}]}`), nil
	}))
	notified := false
	err := pollTracking(t.Context(), db, client, map[string]string{"123": "member"}, func(ctx context.Context, sender string, event orderEvent, msg string) error {
		notified = strings.Contains(msg, "padulong na nimo") && strings.Contains(msg, "abc")
		return nil
	})
	if !notified || err != nil {
		t.Fatal("notification lost chosen language")
	}
}

func TestLocalizedReview(t *testing.T) {
	send := script(t, exchange{"/orders/abc", "", pendingQuote("AbCdEfGh123", time.Minute)}, exchange{"/capabilities", "", liveCaps}, exchange{"/orders/abc", "", pendingQuote("AbCdEfGh123", time.Minute)}, exchange{"/capabilities", "", preview})
	send("language Tagalog", "Tagalog")
	send("status abc", "Kabuuan CAD $31.25", "confirm AbCdEfGh", "Pat 1 Main", "Hat", "Monday", "1234")
	send("language Cebuano", "Bisaya")
	send("status", "Kinatibuk-an CAD $31.25", "Preview ra ni", "Pat 1 Main", "Hat", "Monday", "1234")
	send("confirm AbCdEfGh", "Naka-off")
}

func TestTranslationFormats(t *testing.T) {
	format := regexp.MustCompile(`%[dsvi]`)
	if len(translations) != len(orderPhrases)+len(productPhrases) {
		t.Fatal("duplicate phrase")
	}
	for _, p := range translations {
		for _, v := range []string{p.tl, p.ceb} {
			if v == "" || !slices.Equal(format.FindAllString(p.en, -1), format.FindAllString(v, -1)) {
				t.Errorf("bad translation for %q", p.en)
			}
		}
	}
}
