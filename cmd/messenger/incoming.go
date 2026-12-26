package main

import (
	"net/url"
	"strings"

	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/types/events"
)

func messageText(evt *events.FBMessage) string {
	content := evt.GetConsumerApplication().GetPayload().GetContent()
	if text := content.GetMessageText().GetText(); text != "" {
		return text
	}
	if text := content.GetExtendedTextMessage().GetText().GetText(); text != "" {
		return text
	}
	return sharedCard(evt.GetArmadillo().GetPayload().GetContent().GetExtendedContentMessage())
}

func amazonLink(word string) bool {
	return shortURL(word) != "" || productASIN(strings.Trim(word, `"'()[]<>,.!`)) != ""
}

func sharedCard(card *waArmadilloXMA.ExtendedContentMessage) string {
	text := card.GetMessageText()
	for _, word := range strings.Fields(text) {
		if amazonLink(word) {
			return text
		}
	}
	for _, cta := range card.GetCtas() {
		for _, link := range []string{cta.GetNativeURL(), cta.GetActionURL()} {
			if link = unwrapLink(link); amazonLink(link) {
				return strings.TrimSpace(text + "\n" + link)
			}
		}
	}
	return text
}

func unwrapLink(link string) string {
	u, err := url.Parse(link)
	if err != nil || u.Scheme != "https" {
		return link
	}
	switch u.Host {
	case "l.facebook.com", "lm.facebook.com", "l.messenger.com":
		return u.Query().Get("u")
	}
	return link
}
