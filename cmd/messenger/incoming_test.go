package main

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"go.mau.fi/whatsmeow/proto/waArmadilloApplication"
	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/types"
	"go.mau.fi/whatsmeow/types/events"
)

func TestSharedLinkCards(t *testing.T) {
	const short = "https://a.co/d/Ab12Xy"
	for _, tc := range []struct{ text, native, action, data, want string }{
		{"", short, "", "", short},
		{"", "", short, "", short},
		{"Pila ni?", short, "", "", "Pila ni?\n" + short},
		{"Look " + short, "https://www.amazon.ca/dp/B012345678", "", "", "Look " + short},
		{"", "https://l.facebook.com/l.php?u=https%3A%2F%2Fa.co%2Fd%2FAb12Xy&h=abc", "", "", short},
		{"", "fb-messenger://share", "https://www.amazon.ca/dp/B012345678?ref=x", "", "https://www.amazon.ca/dp/B012345678?ref=x"},
		{"hello", "https://example.org/", "", "", "hello"},
		{"", "https://l.facebook.com/l.php?u=https%3A%2F%2Fexample.org", "", "", unreadableCard},
		{"", "", "", `{"url":"https:\/\/www.amazon.ca\/dp\/B012345678?a=1\u0026b=2"}`, "https://www.amazon.ca/dp/B012345678?a=1&b=2"},
		{"", "https://www.amazon.com/-/fr/hat/dp/B012345678/ref=x", "", "", "https://www.amazon.com/-/fr/hat/dp/B012345678/ref=x"},
		{"", "https://www.amazon.com.example.org/dp/B012345678", "", "", unreadableCard},
	} {
		card := &waArmadilloXMA.ExtendedContentMessage{MessageText: &tc.text, XmaDataclass: &tc.data, Ctas: []*waArmadilloXMA.ExtendedContentMessage_CTA{{NativeURL: &tc.native, ActionURL: &tc.action}}}
		sender := types.NewJID("123", types.MessengerServer)
		event := events.FBMessage{Message: &waArmadilloApplication.Armadillo{Payload: &waArmadilloApplication.Armadillo_Payload{
			Payload: &waArmadilloApplication.Armadillo_Payload_Content{Content: &waArmadilloApplication.Armadillo_Content{
				Content: &waArmadilloApplication.Armadillo_Content_ExtendedContentMessage{ExtendedContentMessage: card}}}}}}
		event.Info.Chat, event.Info.Sender, event.Info.ID, event.Info.Timestamp = sender, sender, "test", time.Now()
		req, ok := config{Members: map[string]string{"123": "one"}}.incoming(&event, time.Now().Add(-time.Minute))
		if ok != (tc.want != "") || req.text != tc.want {
			t.Errorf("%+v gave %q", tc, req.text)
		}
	}
}

func TestUnknownTextGetsAnAnswer(t *testing.T) {
	c := conversation{token: "member", agent: newShoppingAgent("key", "")}
	c.chatOff = true
	if got := c.handle(t.Context(), "blah", "id"); !strings.Contains(got, "CHAT ON") {
		t.Fatal(got)
	}
	if got := c.handle(t.Context(), unreadableCard, "id"); got != noCardLink {
		t.Fatal(got)
	}
	c.agent = nil
	if got := c.handle(t.Context(), "blah", "id"); !strings.Contains(got, "HELP") || strings.Contains(got, "CHAT ON") {
		t.Fatal(got)
	}
	c.token = ""
	if got := c.handle(t.Context(), "blah", "id"); got != "" {
		t.Fatal(got)
	}
}

func TestSharedCardLooksUpProduct(t *testing.T) {
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/products/options" {
			t.Fatalf("unexpected request %s", r.URL)
		}
		return eventPage(`{"asin":"B012345678","title":"Canadian offer","ready":true}`), nil
	}))
	link := "https://www.amazon.com/hat/dp/B012345678?ref=x"
	card := &waArmadilloXMA.ExtendedContentMessage{Ctas: []*waArmadilloXMA.ExtendedContentMessage_CTA{{NativeURL: &link}}}
	c := conversation{client: client, token: "member"}
	if got := c.handle(t.Context(), sharedCard(card), "id"); !strings.Contains(got, "Canadian offer") {
		t.Fatal(got)
	}
}
