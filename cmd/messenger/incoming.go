package main

import (
	"net/url"
	"regexp"
	"strings"

	"go.mau.fi/whatsmeow/proto/waArmadilloXMA"
	"go.mau.fi/whatsmeow/types/events"
)

const unreadableCard = "\x00card"
const noCardLink = "Sorry, I couldn't find an Amazon product in that. Please copy the link and paste it here."

var cardLink = regexp.MustCompile(`https://[^\s"'<>\\]+`)

func messageText(evt *events.FBMessage) string {
	content := evt.GetConsumerApplication().GetPayload().GetContent()
	if text := content.GetMessageText().GetText(); text != "" {
		return text
	}
	if text := content.GetExtendedTextMessage().GetText().GetText(); text != "" {
		return text
	}
	card := evt.GetArmadillo().GetPayload().GetContent().GetExtendedContentMessage()
	if card == nil {
		return ""
	}
	return sharedCard(card)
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
	for _, field := range []string{card.GetXmaDataclass(), card.GetTitleText(), card.GetSubtitleText()} {
		field = strings.NewReplacer(`\/`, "/", `\u0026`, "&").Replace(field)
		for _, link := range cardLink.FindAllString(field, -1) {
			if link = unwrapLink(link); amazonLink(link) {
				return strings.TrimSpace(text + "\n" + link)
			}
		}
	}
	if strings.TrimSpace(text) == "" {
		return unreadableCard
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
