package amazon

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"log"
	"maps"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

//go:embed product.js
var productScript string

var errConfigureVerification = errors.New("could not verify product or selections")

type Item struct {
	ASIN          string            `json:"asin"`
	Variant       map[string]string `json:"variant,omitempty"`
	Customization map[string]string `json:"customization,omitempty"`
	AcceptTerms   bool              `json:"accept_customization_terms,omitempty"`
}

func (i Item) Valid() bool {
	if !productID.MatchString(i.ASIN) || len(i.Customization) > 32 || len(i.Variant) > 16 || (len(i.Customization) > 0 && !i.AcceptTerms) {
		return false
	}
	for _, group := range []map[string]string{i.Variant, i.Customization} {
		for k, v := range group {
			for _, s := range []string{k, v} {
				if s == "" || len(s) > 512 || s != strings.TrimSpace(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 || strings.ContainsRune(s, unicode.ReplacementChar) {
					return false
				}
			}
		}
	}
	return true
}

func (i Item) Equal(other Item) bool {
	return i.ASIN == other.ASIN && i.AcceptTerms == other.AcceptTerms && maps.Equal(i.Variant, other.Variant) && maps.Equal(i.Customization, other.Customization)
}

const (
	MinLines    = 1
	MaxLines    = 10
	MinQuantity = 1
	MaxQuantity = 10
)

type Line struct {
	Item
	Quantity int `json:"quantity"`
}

func (l Line) Valid() bool {
	return l.Item.Valid() && l.Quantity >= MinQuantity && l.Quantity <= MaxQuantity
}

func ValidLines(lines []Line) bool {
	if len(lines) < MinLines || len(lines) > MaxLines {
		return false
	}
	seen := make(map[string]bool, len(lines))
	for _, line := range lines {
		if !line.Valid() || seen[line.ASIN] {
			return false
		}
		seen[line.ASIN] = true
	}
	return true
}

type Product struct {
	ASIN           string                       `json:"asin"`
	Title          string                       `json:"title"`
	Byline         string                       `json:"byline,omitempty"`
	Categories     []string                     `json:"categories,omitempty"`
	Images         []string                     `json:"images,omitempty"`
	Rating         float64                      `json:"rating,omitempty"`
	RatingCount    int                          `json:"rating_count,omitempty"`
	Features       []string                     `json:"features,omitempty"`
	Description    string                       `json:"description,omitempty"`
	Specifications map[string]string            `json:"specifications,omitempty"`
	Price          string                       `json:"price,omitempty"`
	PriceCents     *int                         `json:"price_cents,omitempty"`
	ListPrice      string                       `json:"list_price,omitempty"`
	Availability   string                       `json:"availability,omitempty"`
	Seller         string                       `json:"seller,omitempty"`
	ShipsFrom      string                       `json:"ships_from,omitempty"`
	Delivery       string                       `json:"delivery,omitempty"`
	Returns        string                       `json:"returns,omitempty"`
	Quantities     []int                        `json:"quantities,omitempty"`
	Variants       map[string]map[string]string `json:"variants,omitempty"`
	VariantImages  map[string]string            `json:"variant_images,omitempty"`
	Customizable   bool                         `json:"customizable"`
	Fields         []Field                      `json:"fields,omitempty"`
	Ready          bool                         `json:"ready"`
	Unsupported    string                       `json:"unsupported,omitempty"`
}

type Field struct {
	Label     string   `json:"label"`
	Type      string   `json:"type"`
	Required  bool     `json:"required"`
	Values    []string `json:"values,omitempty"`
	Selected  string   `json:"selected,omitempty"`
	MaxLength int      `json:"max_length,omitempty"`
}

func Discover(ctx context.Context, binary string, item Item) (Product, error) {
	if !item.Valid() {
		return Product{}, errors.New("invalid item")
	}
	return discover(ctx, item, http.DefaultTransport, func() (Product, error) {
		return discoverRendered(ctx, binary, item)
	})
}

// discover reads the public page and falls back to a rendered one when that
// fails or the item needs its interactive form.
func discover(ctx context.Context, item Item, transport http.RoundTripper, rendered func() (Product, error)) (Product, error) {
	if !item.AcceptTerms {
		p, err := discoverCatalog(ctx, item, transport)
		if err == nil || ctx.Err() != nil {
			return p, err
		}
		log.Printf("Product lookup without the browser failed, using the browser: %v", err)
	}
	return rendered()
}

// discoverRendered reads the product in a temporary signed-out browser.
func discoverRendered(ctx context.Context, binary string, item Item) (Product, error) {
	dir, err := os.MkdirTemp("", "amazon-share-catalog-")
	if err != nil {
		return Product{}, err
	}
	defer os.RemoveAll(dir)
	b, err := Open(Config{Profile: dir, Binary: binary}, false)
	if err != nil {
		return Product{}, err
	}
	defer b.Close()
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/dp/" + item.ASIN})
	if err != nil {
		return Product{}, errors.New("product page unavailable")
	}
	s := session{browser: b, page: p}
	defer s.close()
	return s.configure(item, false)
}

func (s session) configure(item Item, add bool) (Product, error) {
	var product Product
	ctx, cancel := context.WithTimeout(s.page.GetContext(), 35*time.Second)
	defer cancel()
	p := s.page.Context(ctx)
	if err := p.WaitLoad(); err != nil {
		return product, errors.New("product load failed")
	}
	doc, err := p.Evaluate(rod.Eval("()=>document").ByObject())
	if err != nil {
		return product, errors.New("product document unavailable")
	}
	defer p.Release(doc)
	result, err := p.Evaluate(rod.Eval(productScript, s.browser.origin, item, add, MaxQuantity).This(doc).ByPromise())
	if err != nil {
		return product, errConfigureVerification
	}
	if err = json.Unmarshal([]byte(result.Value.Str()), &product); err != nil {
		return Product{}, errors.New("unrecognized product response")
	}
	if product.ASIN != item.ASIN || len(item.Variant) > 0 && !maps.Equal(product.Variants[item.ASIN], item.Variant) {
		return Product{}, errors.New("variant does not match ASIN")
	}
	if add && !product.Ready {
		return product, errors.New("incomplete or unsupported product selection")
	}
	return product, nil
}
