package main

import (
	"context"
	"net/http"
	"regexp"
	"slices"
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
	if len(words) == 0 || privateCommand(words[0]) {
		return "", false
	}
	var links []string
	for _, word := range words {
		url := shortURL(word)
		if url == "" {
			if asin := productASIN(strings.Trim(word, `"'()[]<>,.!`)); asin != "" {
				url = "asin " + asin
			} else {
				continue
			}
		}
		if !slices.Contains(links, url) {
			links = append(links, url)
		}
	}
	if len(links) == 0 {
		return "", false
	}
	return c.open(ctx, links), true
}

// open looks up product links and "asin CODE" entries.
func (c *conversation) open(ctx context.Context, links []string) string {
	asking := (c.step == askQuantity || c.step == askChoice) && c.product.unavailable() == "" && links[0] != "asin "+c.product.Item.ASIN
	if len(links) > 1 || len(c.queue) > 0 || asking {
		return c.collect(ctx, links)
	}
	link := links[0]
	if strings.HasPrefix(link, "asin ") {
		reply, _ := c.lookup(ctx, link)
		return reply
	}
	c.product = productSelection{lang: c.lang}
	asin := resolveShortLink(ctx, c.client.Transport, link)
	if asin == "" {
		return c.lang.text("Sorry, that link didn't work. Please open the product on Amazon and share it with me again.")
	}
	reply, _ := c.lookup(ctx, "asin "+asin)
	return reply
}
