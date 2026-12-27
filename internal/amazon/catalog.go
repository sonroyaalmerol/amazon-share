package amazon

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/PuerkitoBio/goquery"
	"github.com/gocolly/colly/v2"
)

const maxCatalogPage = 8 << 20

type catalogTransport struct {
	ctx  context.Context
	base http.RoundTripper
}

func (t catalogTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	return t.base.RoundTrip(req.WithContext(t.ctx))
}

func discoverCatalog(ctx context.Context, item Item, transport http.RoundTripper) (Product, error) {
	if !item.Valid() || item.AcceptTerms {
		return Product{}, errConfigureVerification
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return Product{}, err
	}
	c := colly.NewCollector(colly.AllowedDomains("www.amazon.ca"), colly.StdlibContext(ctx))
	c.IgnoreRobotsTxt = false
	c.Async = false
	c.CacheDir = ""
	c.MaxBodySize = maxCatalogPage + 1
	c.SetClient(&http.Client{
		Transport:     catalogTransport{ctx, transport},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	})
	var body []byte
	c.OnResponse(func(r *colly.Response) {
		if r.StatusCode == http.StatusOK {
			body = r.Body
		}
	})
	err := c.Visit(defaultOrigin + "/dp/" + item.ASIN)
	if ctx.Err() != nil {
		return Product{}, ctx.Err()
	}
	if err != nil {
		return Product{}, err
	}
	if len(body) == 0 || len(body) > maxCatalogPage {
		return Product{}, errors.New("missing or oversized product page")
	}
	doc, err := goquery.NewDocumentFromReader(bytes.NewReader(body))
	if err != nil {
		return Product{}, err
	}
	return parseCatalog(doc, item)
}
