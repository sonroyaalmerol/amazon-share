package amazon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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

const selectedCardMarkup = `<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Mastercard 1234</span></div>`

const latePaymentChangeMarkup = `<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Visa 1234</span></div><div id="checkout-payment-option-panel"><a class="expand-panel-button" href="/checkout/p/test/pay" onclick="if(!window.changeClicks){window.changeClicks=1;window.changeAt=Date.now();return false}if(Date.now()-window.changeAt<1500){document.getElementById('checkout-payment-option-panel').remove();return false}return true">Change</a></div>`

const missingPaymentChangePage = `<script>
function showPaymentInstruments() {
  const panel = document.getElementById('checkout-payment-option-panel')
  panel.innerHTML = '<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label><label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label><div id="checkout-primary-continue-button-id">Use this payment method<input type="submit"></div>'
  document.querySelector('#checkout-primary-continue-button-id input').onclick = function() { if (card.checked) location.href='/checkout/p/test/spc' }
}
</script>
<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Visa 1234</span></div>
<div id="checkout-payment-option-panel"><a class="expand-panel-button" onclick="this.remove();setTimeout(showPaymentInstruments,2500)">Change</a></div>`

const unusedPaymentChangeMarkup = selectedCardMarkup + `<div id="checkout-payment-option-panel"><a class="expand-panel-button" onclick="document.getElementById('subtotals-marketplace-table').remove()">Change</a></div>`

const payPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const visaPayPage = `<label><input type="radio" checked id="card" name="ppw-instrumentRowSelection">Visa ending in 1234</label>
<label><input type="radio" name="ppw-instrumentRowSelection">MasterCard ending in 6789</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const delayedPayPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<div id="late-instrument"></div>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(document.getElementById('card').checked)location.href='/checkout/p/test/spc'"></div>
<script>setTimeout(function(){document.getElementById('late-instrument').innerHTML='<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>'},800)</script>`

const duplicatePayPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<label><input type="radio" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const addressPage = `<div id="shipping-address-selection-panel"><label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(dest.checked)location.href='/checkout/p/test/pay'"></div>`

const delayedAddressPage = `<div id="shipping-address-selection-panel"></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(document.getElementById('dest').checked)location.href='/checkout/p/test/pay'"></div>
<script>setTimeout(function(){document.getElementById('shipping-address-selection-panel').innerHTML='<label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label>'},800)</script>`

const duplicateAddressPage = `<div id="shipping-address-selection-panel"><label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label><label><input type="radio" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(dest.checked)location.href='/checkout/p/test/pay'"></div>`

var addressPageByCase = map[string]string{
	"late address radio": delayedAddressPage,
	"duplicate address":  duplicateAddressPage,
}

func mutateOnSecondQuery(selector, mutation string) string {
	return `<script>const q=Document.prototype.querySelectorAll;let n=0;Document.prototype.querySelectorAll=function(s){const r=q.call(this,s);if(s==='` + selector + `'&&n++===1){` + mutation + `return q.call(this,s)}return r}</script>`
}

const delayedReviewPanel = `<section id="checkout-delivery-address-panel">` +
	`<h2 class="a-color-base">Delivering to Alex</h2>` +
	`<span id="deliver-to-address-text">32 Main, Toronto</span></section>` +
	selectedCardMarkup +
	`<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>` +
	`<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset></div>` +
	`<div id="subtotals-marketplace-table"><div>Items:</div><div class="order-summary-line-definition">$10.00</div>` +
	`<div>Order Total:</div><div class="order-summary-line-definition">$12.10</div></div>`

var delayedReviewPage = `<!doctype html><html lang="en-ca"><body><div id="panels">` + delayedReviewPanel + `</div>` +
	`<form action="/submitted" method="post" id="submitOrderButtonId"><input type="submit" name="placeYourOrder1"></form>` +
	`<script>const q=Document.prototype.querySelectorAll;let hidden=false;` +
	`Document.prototype.querySelectorAll=function(s){` +
	`if(!hidden&&s==='#submitOrderButtonId input[name="placeYourOrder1"]'){` +
	`hidden=true;const p=document.getElementById('panels'),html=p.innerHTML;p.remove();` +
	`setTimeout(function(){document.body.insertAdjacentHTML('afterbegin','<div id="panels">'+html+'</div>')},500)}` +
	`return q.call(this,s)}</script></body></html>`

var reviewPageByCase = map[string]string{
	"late review panels": delayedReviewPage,
}

func TestCanadianCheckout(t *testing.T) {
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	b, err := Open(Config{Profile: t.TempDir(), AllowCanadianDollarSign: true, disableComponentUpdate: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	for _, tc := range []struct {
		name, old, replacement, address, card, pay string
		allow                                      bool
		wantErr                                    string
	}{
		{"local dollars", "", "", "", "", "", true, ""},
		{"strict currency", "", "", "", "", "", false, "failed preview verification"},
		{"foreign currency", "Items:", "Items: USD", "", "", "", true, "failed preview verification"},
		{"conversion", "</body>", "<div id=checkout-currency-converter-footer>Conversion available</div></body>", "", "", "", true, "failed preview verification"},
		{"other locale", "en-ca", "en-us", "", "", "", true, "failed preview verification"},
		{"wrong item", "B000ABC123", "B000ABC124", "", "", "", true, "failed preview verification"},
		{"two units", `<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset>`, `<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">2</span></fieldset>`, "", "", "", true, "failed preview verification"},
		{"id outside item", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span><div class="checkout-experience-item-block">`, "", "", "", true, "failed preview verification"},
		{"late item", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, mutateOnSecondQuery(`[data-testid^="Item_asin_"]`, `const b=document.querySelector('.checkout-experience-item-block'),e=document.createElement('span');e.hidden=true;e.dataset.testid='Item_asin_0_0_0';e.textContent='B000ABC123';b.appendChild(e);`), "", "", "", true, ""},
		{"late line", "<div class=\"checkout-experience-item-block\"><span hidden data-testid=\"Item_asin_0_0_0\">B000ABC123</span>\n<fieldset id=\"lineItemQuantity_1\"><span data-a-selector=\"inner-value\">1</span></fieldset></div>", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>` + mutateOnSecondQuery(`.checkout-experience-item-block`, `const d=document.createElement('div');d.className='checkout-experience-item-block';d.innerHTML='<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset>';d.prepend(document.querySelector('[data-testid^="Item_asin_"]'));document.body.append(d);`), "", "", "", true, ""},
		{"missing item", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, "", "", "", "", true, "waiting for preview: context deadline exceeded"},
		{"duplicate item ids", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span><span hidden data-testid="Item_asin_0_0_1">B000ABC123</span>`, "", "", "", true, "failed preview verification"},
		{"wrong address", "32 Main", "32 Main Unit B", "", "", "", true, "failed preview verification"},
		{"unsaved address", "", "", "Alex 99 Other Toronto", "", "", true, "waiting for addressChoose: context deadline exceeded"},
		{"late address radio", "", "", "", "", "", true, ""},
		{"duplicate address", "", "", "", "", "", true, "failed addressChoose verification"},
		{"late matching payment", "", "", "", "", delayedPayPage, true, ""},
		{"duplicate payment", "", "", "", "", duplicatePayPage, true, "failed cardChoose verification"},
		{"second payment", "Mastercard 1234", "Mastercard 1234 and gift balance", "", "", "", true, "failed cardVerify verification"},
		{"zero total", "$12.10", "$0.00", "", "", "", true, "failed preview verification"},
		{"regulatory fee row", "<div>Order Total:</div>", "<div>Estimated Regulatory Fees:</div><div class=\"order-summary-line-definition\">$0.50</div>\n<div>Order Total:</div>", "", "", "", true, ""},
		{"unknown summary row", "<div>Order Total:</div>", "<div>Estimated Tariffs:</div><div class=\"order-summary-line-definition\">$0.50</div>\n<div>Order Total:</div>", "", "", "", true, "failed preview verification"},
		{"unticked subscribe and save", "</fieldset></div>", "</fieldset><div id=\"sns-item-v2-0\"><div id=\"sns-item-v2-0-heading\"><h3>Subscribe &amp; Save:</h3></div><label><input type=\"checkbox\" id=\"sns-item-v2-checkbox\"> Save up to 5% on future auto-deliveries</label><select id=\"sns-item-v2-period\"><option>Every 1 month</option><option>Every 2 months</option></select></div></div>", "", "", "", true, ""},
		{"ticked subscribe and save", "</fieldset></div>", "</fieldset><div id=\"sns-item-v2-0\"><div id=\"sns-item-v2-0-heading\"><h3>Subscribe &amp; Save:</h3></div><label><input type=\"checkbox\" id=\"sns-item-v2-checkbox\" checked> Save up to 5% on future auto-deliveries</label><select id=\"sns-item-v2-period\"><option>Every 1 month</option><option>Every 2 months</option></select></div></div>", "", "", "", true, "failed preview verification"},
		{"recurring wording beside subscribe and save", "</fieldset></div>", "</fieldset><div id=\"sns-item-v2-0\"><div id=\"sns-item-v2-0-heading\"><h3>Subscribe &amp; Save:</h3></div><label><input type=\"checkbox\" id=\"sns-item-v2-checkbox\"> Save up to 5% on future auto-deliveries</label><select id=\"sns-item-v2-period\"><option>Every 1 month</option></select></div><p>Subscribe &amp; Save eligible</p></div>", "", "", "", true, "failed preview verification"},
		{"subscribe and save without checkbox", "</fieldset></div>", "</fieldset><div id=\"sns-item-v2-0\"><div id=\"sns-item-v2-0-heading\"><h3>Subscribe &amp; Save:</h3></div><label> Save up to 5% on future auto-deliveries</label><select id=\"sns-item-v2-period\"><option>Every 1 month</option><option>Every 2 months</option></select></div></div>", "", "", "", true, "failed preview verification"},
		{"two subscribe and save checkboxes", "</fieldset></div>", "</fieldset><div id=\"sns-item-v2-0\"><div id=\"sns-item-v2-0-heading\"><h3>Subscribe &amp; Save:</h3></div><label><input type=\"checkbox\" id=\"sns-item-v2-checkbox\"> Save up to 5% on future auto-deliveries</label><label><input type=\"checkbox\"> Save up to 5% on future auto-deliveries</label><select id=\"sns-item-v2-period\"><option>Every 1 month</option><option>Every 2 months</option></select></div></div>", "", "", "", true, "failed preview verification"},
		{"co-branded card", "", "", "", "Example Trust Bank Mastercard Card Co •••• 1234", "", true, ""},
		{"co-branded visa", "Mastercard 1234", "Visa 1234", "", "Example Trust Bank Visa Card Co •••• 1234", visaPayPage, true, ""},
		{"co-branded ending in", "", "", "", "Example Trust Bank Mastercard Card Co ending in 1234", "", true, ""},
		{"last network wins", "", "", "", "Example Visa Mastercard Card Co •••• 1234", "", true, ""},
		{"similar brand word", "Mastercard 1234", "Visa 1234", "", "Visage Card •••• 1234", visaPayPage, true, "failed cardChoose verification"},
		{"co-branded wrong brand", "", "", "", "Example Trust Bank Visa Card Co •••• 1234", "", true, "failed cardChoose verification"},
		{"co-branded wrong digits", "", "", "", "Example Trust Bank Mastercard Card Co •••• 9999", "", true, "waiting for cardChoose: context deadline exceeded"},
		{"late payment change", selectedCardMarkup, latePaymentChangeMarkup, "", "", "", true, ""},
		{"missing payment change button", "", "", "", "", missingPaymentChangePage, true, ""},
		{"matching card ignores change", selectedCardMarkup, unusedPaymentChangeMarkup, "", "", "", true, ""},
		{"late review panels", "", "", "", "", "", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.old != "" && !strings.Contains(reviewPage, tc.old) {
				t.Fatalf("replacement source %q missing from reviewPage", tc.old)
			}
			address := tc.address
			if address == "" {
				address = savedAddress
			}
			card := tc.card
			if card == "" {
				card = "Example MasterCard® •••• 1234"
			}
			b.allowCanadianDollarSign = tc.allow
			pay := tc.pay
			if pay == "" {
				pay = payPage
			}
			cart := &cartServer{checkoutPath: "/checkout/p/test/address"}
			if tc.name == "late payment change" || tc.name == "matching card ignores change" || tc.name == "late review panels" {
				cart.checkoutPath = "/checkout/p/test/spc"
			}
			var spcViews atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				switch r.URL.Path {
				case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy":
					cart.ServeHTTP(w, r)
				case "/dp/B000ABC123":
					io.WriteString(w, fixture)
				case "/cart":
					addOrderLine(cart)
					http.Redirect(w, r, cartPath, http.StatusSeeOther)
				case "/checkout/p/test/address":
					page, ok := addressPageByCase[tc.name]
					if !ok {
						page = addressPage
					}
					io.WriteString(w, page)
				case "/checkout/p/test/pay":
					io.WriteString(w, shippingSummary+pay)
				case "/checkout/p/test/spc":
					if tc.name == "late payment change" && spcViews.Add(1) > 1 {
						io.WriteString(w, reviewPage)
						return
					}
					page, ok := reviewPageByCase[tc.name]
					if !ok {
						page = strings.Replace(reviewPage, tc.old, tc.replacement, 1)
					}
					io.WriteString(w, page)
				case "/submitted":
					t.Error("preview submitted a purchase")
				}
			}))
			defer server.Close()
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			err := b.Preview(ctx, Pair{address, card}, Item{ASIN: "B000ABC123"})
			if tc.wantErr == "" && err != nil {
				t.Fatalf("preview for %s returned %v, want no error", tc.name, err)
			}
			if tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("preview for %s returned %v, want error %q", tc.name, err, tc.wantErr)
			}
		})
	}
}
