package amazon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const shippingSummary = `<section id="checkout-delivery-address-panel">
<h2 class="a-color-base">Delivering to Alex</h2>
<span id="deliver-to-address-text">32 Main, Toronto</span></section>`

const reviewPage = `<!doctype html><html lang="en-ca"><body>` + shippingSummary + `
<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Mastercard 1234</span></div>
<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>
<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset></div>
<div id="subtotals-marketplace-table"><div>Items:</div><div class="order-summary-line-definition">$10.00</div>
<div>Order Total:</div><div class="order-summary-line-definition">$12.10</div></div>
<form action="/submitted" method="post" id="submitOrderButtonId"><input type="submit" name="placeYourOrder1"></form></body></html>`

func TestCanadianCheckout(t *testing.T) {
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	b, err := Open(Config{Profile: t.TempDir(), AllowCanadianDollarSign: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, tc := range []struct {
		name, old, replacement string
		allow, passes          bool
	}{
		{"local dollars", "", "", true, true},
		{"strict currency", "", "", false, false},
		{"foreign currency", "Items:", "Items: USD", true, false},
		{"conversion", "</body>", "<div id=checkout-currency-converter-footer>Conversion available</div></body>", true, false},
		{"other locale", "en-ca", "en-us", true, false},
		{"wrong item", "B000ABC123", "B000ABC124", true, false},
		{"wrong address", "32 Main", "32 Main Unit B", true, false},
		{"second payment", "Mastercard 1234", "Mastercard 1234 and gift balance", true, false},
		{"price increased", "$12.10", "$12.11", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b.allowCanadianDollarSign = tc.allow
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				switch r.URL.Path {
				case "/gp/cart/view.html", "/dp/B000ABC123":
					io.WriteString(w, fixture)
				case "/cart":
					io.WriteString(w, `<span id="nav-cart-count">1</span><input type="button" name="proceedToRetailCheckout" onclick="location.href='/checkout/p/test/address'">`)
				case "/checkout/p/test/address":
					io.WriteString(w, `<div id="shipping-address-selection-panel"><label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(dest.checked)location.href='/checkout/p/test/pay'"></div>`)
				case "/checkout/p/test/pay":
					io.WriteString(w, shippingSummary+`<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`)
				case "/checkout/p/test/spc":
					io.WriteString(w, strings.Replace(reviewPage, tc.old, tc.replacement, 1))
				case "/submitted":
					t.Error("preview submitted a purchase")
				}
			}))
			defer server.Close()
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			err := b.Preview(ctx, Pair{"Alex 32 Main Toronto", "Example MasterCard® •••• 1234"}, Item{ASIN: "B000ABC123"}, 1210)
			expected := "failed preview verification"
			if tc.name == "second payment" {
				expected = "failed cardVerify verification"
			}
			if (err == nil) != tc.passes || (err != nil && err.Error() != expected) {
				t.Fatalf("preview returned %v", err)
			}
		})
	}
}
