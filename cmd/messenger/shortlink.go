package main

import (
	"context"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var shortProductLink = regexp.MustCompile(`^(?i:(?:https://)?(a\.co|amzn\.to))/((?:d/)?[A-Za-z0-9_-]{1,64})/?(?:[?#]\S*)?$`)

func shortURL(word string) string {
	m := shortProductLink.FindStringSubmatch(strings.Trim(word, `"'()[]<>,.!`))
	if m == nil {
		return ""
	}
	return "https://" + strings.ToLower(m[1]) + "/" + m[2]
}

func resolveShortLink(ctx context.Context, transport http.RoundTripper, link string) string {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := newCatalogClient(transport)
	for range 3 {
		target := shortURL(link)
		if target == "" {
			return ""
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			return ""
		}
		resp, err := client.Do(req)
		if err != nil {
			return ""
		}
		resp.Body.Close()
		switch resp.StatusCode {
		case 301, 302, 303, 307, 308:
		default:
			return ""
		}
		loc, err := resp.Location()
		if err != nil || loc.Scheme != "https" || loc.User != nil {
			return ""
		}
		switch strings.ToLower(loc.Host) {
		case "www.amazon.ca", "amazon.ca", "www.amazon.com", "amazon.com":
			return productASIN("https://amazon.ca" + loc.EscapedPath())
		case "a.co", "amzn.to":
			link = loc.String()
		default:
			return ""
		}
	}
	return ""
}

func (c *conversation) sharedProduct(ctx context.Context, text string) (string, bool) {
	words := strings.Fields(text)
	if len(words) > 0 && strings.EqualFold(words[0], "ask") {
		words = words[1:]
	}
	if len(words) == 0 || privateCommand(words[0]) {
		return "", false
	}
	var link string
	for _, word := range words {
		url := shortURL(word)
		if url == "" {
			if asin := productASIN(strings.Trim(word, `"'()[]<>,.!`)); asin != "" {
				url = "asin " + asin
			} else {
				continue
			}
		}
		if link != "" && link != url {
			c.product = productSelection{lang: c.lang}
			return c.lang.text("Send one product link at a time."), true
		}
		link = url
	}
	if link == "" {
		return "", false
	}
	if strings.HasPrefix(link, "asin ") {
		if strings.HasPrefix(strings.ToLower(text), "ask ") {
			return "", false
		}
		return c.product.handle(ctx, c.client, c.token, link)
	}
	c.product = productSelection{lang: c.lang}
	asin := resolveShortLink(ctx, c.client.Transport, link)
	if asin == "" {
		return c.lang.text("I couldn't resolve that Amazon link. Send the full Amazon.ca product link or asin followed by its ten-character product ID."), true
	}
	return c.product.handle(ctx, c.client, c.token, "asin "+asin)
}
