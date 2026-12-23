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

const savedAddress = "Alex 32 Main Toronto"

func mutateOnSecondQuery(selector, mutation string) string {
	return `<script>const q=Document.prototype.querySelectorAll;let n=0;Document.prototype.querySelectorAll=function(s){const r=q.call(this,s);if(s==='` + selector + `'&&n++===1){` + mutation + `return q.call(this,s)}return r}</script>`
}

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
		name, old, replacement, address string
		allow                           bool
		wantErr                         string
	}{
		{"local dollars", "", "", "", true, ""},
		{"strict currency", "", "", "", false, "failed preview verification"},
		{"foreign currency", "Items:", "Items: USD", "", true, "failed preview verification"},
		{"conversion", "</body>", "<div id=checkout-currency-converter-footer>Conversion available</div></body>", "", true, "failed preview verification"},
		{"other locale", "en-ca", "en-us", "", true, "failed preview verification"},
		{"wrong item", "B000ABC123", "B000ABC124", "", true, "failed preview verification"},
		{"id outside item", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span><div class="checkout-experience-item-block">`, "", true, "failed preview verification"},
		{"late item", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, mutateOnSecondQuery(`[data-testid^="Item_asin_"]`, `const b=document.querySelector('.checkout-experience-item-block'),e=document.createElement('span');e.hidden=true;e.dataset.testid='Item_asin_0_0_0';e.textContent='B000ABC123';b.appendChild(e);`), "", true, ""},
		{"late line", "<div class=\"checkout-experience-item-block\"><span hidden data-testid=\"Item_asin_0_0_0\">B000ABC123</span>\n<fieldset id=\"lineItemQuantity_1\"><span data-a-selector=\"inner-value\">1</span></fieldset></div>", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>` + mutateOnSecondQuery(`.checkout-experience-item-block`, `const d=document.createElement('div');d.className='checkout-experience-item-block';d.innerHTML='<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset>';d.prepend(document.querySelector('[data-testid^="Item_asin_"]'));document.body.append(d);`), "", true, ""},
		{"missing item", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, "", "", true, "waiting for preview: context deadline exceeded"},
		{"duplicate item ids", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span><span hidden data-testid="Item_asin_0_0_1">B000ABC123</span>`, "", true, "failed preview verification"},
		{"wrong address", "32 Main", "32 Main Unit B", "", true, "failed preview verification"},
		{"unsaved address", "", "", "Alex 99 Other Toronto", true, "failed addressChoose verification"},
		{"second payment", "Mastercard 1234", "Mastercard 1234 and gift balance", "", true, "failed cardVerify verification"},
		{"price increased", "$12.10", "$12.11", "", true, "failed preview verification"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.old != "" && !strings.Contains(reviewPage, tc.old) {
				t.Fatalf("replacement source %q missing from reviewPage", tc.old)
			}
			address := tc.address
			if address == "" {
				address = savedAddress
			}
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
			err := b.Preview(ctx, Pair{address, "Example MasterCard® •••• 1234"}, Item{ASIN: "B000ABC123"}, 1210)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("preview for %s returned %v, want no error", tc.name, err)
			}
			if tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("preview for %s returned %v, want error %q", tc.name, err, tc.wantErr)
			}
		})
	}
}
