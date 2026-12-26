package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"
)

var (
	asinPattern   = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	productLink   = regexp.MustCompile(`^https://(?:www\.)?amazon\.(?:ca|com)/(?:[^/?#\s]+/){0,4}(?:dp|gp/product|gp/aw/d)/([A-Za-z0-9]{10})(?:[/?#]\S*)?$`)
	catalogClient = newCatalogClient(nil)
)

func productASIN(text string) string {
	if match := productLink.FindStringSubmatch(text); match != nil {
		return strings.ToUpper(match[1])
	}
	if code, ok := strings.CutPrefix(strings.ToLower(text), "asin "); ok {
		if asin := strings.ToUpper(code); asinPattern.MatchString(asin) {
			return asin
		}
	}
	return ""
}

func newCatalogClient(transport http.RoundTripper) *http.Client {
	return &http.Client{Transport: transport, Timeout: 55 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type httpError int

func (e httpError) Error() string { return http.StatusText(int(e)) }

func api(ctx context.Context, client *http.Client, token, path, key string, body, out any) error {
	method := http.MethodGet
	var reader io.Reader
	if body != nil {
		method = http.MethodPost
		data, err := json.Marshal(body)
		if err != nil {
			return err
		}
		if len(data) > 16384 {
			return httpError(413)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://127.0.0.1:8787/v1"+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return httpError(resp.StatusCode)
	}
	const limit = 16 << 20
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) > limit {
		return errors.New("invalid API response")
	}
	return json.Unmarshal(data, out)
}
