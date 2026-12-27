package amazon

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestCatalogFetch(t *testing.T) {
	for _, tc := range []struct {
		name, rule  string
		status      int
		wantProduct bool
	}{
		{"product", "Allow: /", 200, true},
		{"blocked", "Disallow: /dp/", 200, false},
		{"redirect", "Allow: /", 302, false},
		{"unavailable", "Allow: /", 503, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requests := 0
			p, err := discoverCatalog(t.Context(), Item{ASIN: "B0DMVWX71C"}, roundTrip(func(r *http.Request) (*http.Response, error) {
				requests++
				if r.Method != "GET" || r.URL.Scheme != "https" || r.URL.Host != "www.amazon.ca" || r.Header.Get("Cookie") != "" {
					t.Fatal("unexpected request")
				}
				status, content := 200, "User-agent: *\n"+tc.rule+"\n"
				switch r.URL.Path {
				case "/robots.txt":
				case "/dp/B0DMVWX71C":
					status, content = tc.status, productHTML
				default:
					t.Fatal("unexpected path")
				}
				h := http.Header{}
				if status == 302 {
					h.Set("Location", "https://www.amazon.ca/elsewhere")
				}
				return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(strings.NewReader(content)), Request: r}, nil
			}))
			if (err == nil) != tc.wantProduct || tc.wantProduct && p.Title != "Test & Co" {
				t.Fatalf("got %+v, %v", p, err)
			}
			want := 2
			if tc.name == "blocked" {
				want = 1
			}
			if requests != want {
				t.Fatalf("got %d requests, want %d", requests, want)
			}
		})
	}
}

func TestCatalogDetails(t *testing.T) {
	p, err := parseHTML(t, productHTML+`
 <div id="bylineInfo">Store</div>
 <div id="wayfinding-breadcrumbs_feature_div"><a>Home</a><a>Office</a></div>
 <div id="feature-bullets"><li><span class="a-list-item">Light</span></li></div>
 <div id="productDescription">Portable lamp</div>
 <table id="productOverview_feature_div"><tr><td>Color</td><td>Blue</td></tr></table>
 <span id="acrPopover" title="4.7 out of 5 stars"></span><span id="acrCustomerReviewText">1,203 ratings</span>
 <div id="corePrice_feature_div"><span class="priceToPay"><span class="a-offscreen">CDN $1,223.05</span></span>
 <span class="basisPrice"><span class="a-offscreen">$1,300.00</span></span></div>
 <span id="availability">In Stock</span><div id="sellerProfileTriggerId">Seller</div>
 <div id="fulfillerInfoFeature_feature_div"><span class="offer-display-feature-text-message">Amazon</span></div>
 <div id="mir-layout-DELIVERY_BLOCK-slot-PRIMARY_DELIVERY_MESSAGE_LARGE">Tomorrow</div>
 <div id="returnsInfoFeature_feature_div"><span class="offer-display-feature-text-message">Free</span></div>
 <img id="landingImage" src="https://m.media-amazon.com/images/I/x._AC_SL1500_.jpg">
 <img class="swatch-image" alt="Blue" src="https://m.media-amazon.com/images/I/y._AC_.jpg">
 <script id="twister-js-init-dpx-data">{"dimensions":["color"],"dimensionValuesDisplayData":{"B0DMVWX71C":["Blue"]}}</script>`)
	if err != nil {
		t.Fatal(err)
	}
	if p.Byline != "Store" || strings.Join(p.Categories, "/") != "Home/Office" || strings.Join(p.Features, "") != "Light" ||
		p.Description != "Portable lamp" || p.Specifications["Color"] != "Blue" || p.Rating != 4.7 || p.RatingCount != 1203 {
		t.Errorf("unexpected details: %+v", p)
	}
	if p.PriceCents == nil || *p.PriceCents != 122305 || p.ListPrice != "$1,300.00" || p.Availability != "In Stock" ||
		p.Seller != "Seller" || p.ShipsFrom != "Amazon" || p.Delivery != "Tomorrow" || p.Returns != "Free" {
		t.Errorf("unexpected offer: %+v", p)
	}
	if strings.Join(p.Images, "") != "https://m.media-amazon.com/images/I/x.jpg" || p.VariantImages[p.ASIN] != "https://m.media-amazon.com/images/I/y.jpg" {
		t.Errorf("unexpected images: %v %v", p.Images, p.VariantImages)
	}
}

func TestCatalogCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	_, err := discoverCatalog(ctx, Item{ASIN: "B0DMVWX71C"}, roundTrip(func(r *http.Request) (*http.Response, error) {
		cancel()
		if !errors.Is(r.Context().Err(), context.Canceled) {
			t.Fatal("request ignored cancellation")
		}
		return nil, r.Context().Err()
	}))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestCatalogUnverifiedPage(t *testing.T) {
	for _, body := range []string{"Continue shopping", productHTML + strings.Repeat(" ", maxCatalogPage)} {
		_, err := discoverCatalog(t.Context(), Item{ASIN: "B0DMVWX71C"}, roundTrip(func(r *http.Request) (*http.Response, error) {
			page := body
			if r.URL.Path == "/robots.txt" {
				page = "User-agent: *\nAllow: /\n"
			}
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(page)), Request: r}, nil
		}))
		if err == nil {
			t.Fatal("accepted unverified response")
		}
	}
}

func TestDiscoverWithoutBrowser(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := Discover(ctx, "/no-browser", Item{ASIN: "B0DMVWX71C"})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected cancellation before network or browser access, got %v", err)
	}
}

func TestCatalogMultiplePrices(t *testing.T) {
	p, err := parseHTML(t, productHTML+`<span id="priceblock_ourprice">$11.00</span><span id="priceblock_dealprice">$9.50</span>`)
	if err != nil || p.PriceCents != nil || p.Price != "$11.00 / $9.50" {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestDiscoverFallsBackToBrowser(t *testing.T) {
	page := func(body string) roundTrip {
		return func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/robots.txt" {
				return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Request: r}, nil
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
		}
	}
	for _, tc := range []struct {
		name, body string
		item       Item
		want       string
	}{
		{"readable page", productHTML, Item{ASIN: "B0DMVWX71C"}, "Test & Co"},
		{"interstitial", "<button>Continue shopping</button>", Item{ASIN: "B0DMVWX71C"}, "rendered"},
		{"interactive form", productHTML, Item{ASIN: "B0DMVWX71C", AcceptTerms: true}, "rendered"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, err := discover(t.Context(), tc.item, page(tc.body), func() (Product, error) { return Product{Title: "rendered"}, nil })
			if err != nil || p.Title != tc.want {
				t.Fatalf("got %q, %v", p.Title, err)
			}
		})
	}
}

func TestCatalogSubscribeAndSaveForms(t *testing.T) {
	const form = `<form id="addToCart"><input type="hidden" id="ASIN" name="ASIN" value="B0DMVWX71C"></form>`
	const buy = `<form id="addToCart"><input type="hidden" id="ASIN" name="ASIN" value="B0DMVWX71C"><input type="submit" id="add-to-cart-button"></form>`
	const title = `<h1 id="productTitle">Vitamins</h1>`
	if p, err := parseHTML(t, title+buy+form); err != nil || !p.Ready {
		t.Fatalf("%+v %v", p, err)
	}
	if _, err := parseHTML(t, title+buy+strings.Replace(form, "B0DMVWX71C", "B000ABC123", 1)); !errors.Is(err, errASIN) {
		t.Fatalf("accepted a form for another product: %v", err)
	}
}
