package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	asinPattern   = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	productLink   = regexp.MustCompile(`^https://(?:www\.)?amazon\.ca/(?:[^/?#\s]+/dp|dp|gp/product|gp/aw/d)/([A-Za-z0-9]{10})(?:[/?#]\S*)?$`)
	catalogClient = newCatalogClient(nil)
)

func newCatalogClient(transport http.RoundTripper) *http.Client {
	return &http.Client{
		Transport:     transport,
		Timeout:       55 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func reply(ctx context.Context, token, text string) string {
	return catalogReply(ctx, catalogClient, token, text)
}

func catalogReply(ctx context.Context, client *http.Client, token, text string) string {
	text = strings.TrimSpace(text)
	switch strings.ToLower(text) {
	case "ping":
		return "pong"
	case "help":
		if token == "" {
			return "Send ping to test the connection. Product lookup is disabled."
		}
		return "Send an Amazon.ca product link or asin B012345678 for the title and price. I can't place orders."
	}
	if token == "" {
		return ""
	}
	if match := productLink.FindStringSubmatch(text); match != nil {
		text = strings.ToUpper(match[1])
	} else if code, ok := strings.CutPrefix(text, "asin "); ok {
		text = strings.ToUpper(code)
	} else {
		return ""
	}
	if !asinPattern.MatchString(text) {
		return ""
	}
	asin := text
	const unavailable = "I couldn't look up this product."
	body := strings.NewReader(`{"asin":"` + asin + `"}`)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://127.0.0.1:8787/v1/products/options", body)
	if err != nil {
		return unavailable
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return unavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return unavailable
	}
	var product struct {
		ASIN  string `json:"asin"`
		Title string `json:"title"`
		Price string `json:"price"`
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || json.Unmarshal(data, &product) != nil || product.ASIN != asin || strings.TrimSpace(product.Title) == "" {
		return unavailable
	}
	if strings.TrimSpace(product.Price) == "" {
		product.Price = "Price unavailable"
	}
	return product.Title + "\n" + product.Price
}
