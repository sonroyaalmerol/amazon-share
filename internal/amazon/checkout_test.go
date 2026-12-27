package amazon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

const shippingSummary = `<section id="checkout-delivery-address-panel">
<h2 class="a-color-base">Delivering to Alex</h2>
<span id="deliver-to-address-text">32 Main, Toronto</span></section>`

const orderTotalRow = `<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">$12.10</div>`

const reviewPage = `<!doctype html><html lang="en-ca"><body>` + shippingSummary + `
<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Mastercard 1234</span></div>
<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>
<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset></div>
<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_1_0_0">B000DEF456</span>
<fieldset id="lineItemQuantity_2"><span data-a-selector="inner-value">2</span></fieldset></div>
<div id="subtotals-marketplace-table"><div class="order-summary-line-term">Items (3):</div><div class="order-summary-line-definition">$10.00</div>
<div class="order-summary-line-term">Free Shipping:</div><div class="order-summary-line-definition">$0.00</div>
<div class="order-summary-line-term">Import Fees Deposit</div><div class="order-summary-line-definition">$0.10</div>
<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">$12.10</div></div>
<form action="/submitted" method="post" id="submitOrderButtonId"><input type="submit" name="placeYourOrder1"></form></body></html>`

const savedAddress = "Alex 32 Main Toronto"

const selectedCardMarkup = `<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Mastercard 1234</span></div>`

const checkoutDelayMS = 400

const latePaymentChangeMarkup = `<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Visa 1234</span></div><div id="checkout-payment-option-panel"><a class="expand-panel-button" href="/checkout/p/test/pay" onclick="if(!window.changeClicks){window.changeClicks=1;window.changeAt=Date.now();return false}if(Date.now()-window.changeAt<400){document.getElementById('checkout-payment-option-panel').remove();return false}return true">Change</a></div>`

const missingPaymentChangePage = `<script>
function showPaymentInstruments() {
  const panel = document.getElementById('checkout-payment-option-panel')
  panel.innerHTML = '<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label><label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label><div id="checkout-primary-continue-button-id">Use this payment method<input type="submit"></div>'
  document.querySelector('#checkout-primary-continue-button-id input').onclick = function() { if (card.checked) location.href='/checkout/p/test/spc' }
}
</script>
<div id="selected-payment-methods-list-container"><span id="payment-option-text-default">Paying with Visa 1234</span></div>
<div id="checkout-payment-option-panel"><a class="expand-panel-button" onclick="this.remove();setTimeout(showPaymentInstruments,1000)">Change</a></div>`

const unusedPaymentChangeMarkup = selectedCardMarkup + `<div id="checkout-payment-option-panel"><a class="expand-panel-button" onclick="document.getElementById('subtotals-marketplace-table').remove()">Change</a></div>`

const payPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const visaPayPage = `<label><input type="radio" checked id="card" name="ppw-instrumentRowSelection">Visa ending in 1234</label>
<label><input type="radio" name="ppw-instrumentRowSelection">MasterCard ending in 6789</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const amexPayPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<label><input type="radio" id="card" name="ppw-instrumentRowSelection">Amex ending in 1234</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const delayedPayPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<div id="late-instrument"></div>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(document.getElementById('card').checked)location.href='/checkout/p/test/spc'"></div>
<script>setTimeout(function(){document.getElementById('late-instrument').innerHTML='<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>'},500)</script>`

const duplicatePayPage = `<label><input type="radio" checked name="ppw-instrumentRowSelection">Visa ending in 6789</label>
<label><input type="radio" id="card" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<label><input type="radio" name="ppw-instrumentRowSelection">MasterCard ending in 1234</label>
<div id="checkout-primary-continue-button-id">Use this payment method<input type="submit" onclick="if(card.checked)location.href='/checkout/p/test/spc'"></div>`

const addressPage = `<div id="shipping-address-selection-panel"><label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(dest.checked)location.href='/checkout/p/test/pay'"></div>`

const delayedAddressPage = `<div id="shipping-address-selection-panel"></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(document.getElementById('dest').checked)location.href='/checkout/p/test/pay'"></div>
<script>setTimeout(function(){document.getElementById('shipping-address-selection-panel').innerHTML='<label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label>'},500)</script>`

const duplicateAddressPage = `<div id="shipping-address-selection-panel"><label><input type="radio" id="dest" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label><label><input type="radio" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alex</span><span>32 MAIN, TORONTO</span></div></label></div>
<div id="checkout-primary-continue-button-id">Deliver to this address<input type="submit" onclick="if(dest.checked)location.href='/checkout/p/test/pay'"></div>`

var severalAddressPage = strings.Replace(addressPage, `</label></div>`, `</label><label><input type="radio" name="destinationSubmissionUrl"><div class="destination-data-alignment"><span>Alexandra</span><span>45 MAIN, TORONTO</span></div></label></div>`, 1)

var addressPageByCase = map[string]string{
	"late address radio": delayedAddressPage,
	"duplicate address":  duplicateAddressPage,
	"several people":     severalAddressPage,
	"one of several":     severalAddressPage,
	"spaced postal code": strings.Replace(addressPage, "TORONTO</span>", "TORONTO</span><span>M1K5J3</span>", 1),
	"joined postal code": strings.Replace(addressPage, "TORONTO</span>", "TORONTO</span><span>M1K 5J3</span>", 1),
}

func mutateAfterFirstQuery(selector, mutation string) string {
	return `<script>const q=Document.prototype.querySelectorAll;let n=0;Document.prototype.querySelectorAll=function(s){const r=q.call(this,s);if(s==='` + selector + `'&&n++===0)queueMicrotask(()=>{` + mutation + `});return r}</script>`
}

const delayedReviewPanel = `<section id="checkout-delivery-address-panel">` +
	`<h2 class="a-color-base">Delivering to Alex</h2>` +
	`<span id="deliver-to-address-text">32 Main, Toronto</span></section>` +
	selectedCardMarkup +
	`<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>` +
	`<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset></div>` +
	`<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_1_0_0">B000DEF456</span>` +
	`<fieldset id="lineItemQuantity_2"><span data-a-selector="inner-value">2</span></fieldset></div>` +
	`<div id="subtotals-marketplace-table"><div class="order-summary-line-term">Items (3):</div><div class="order-summary-line-definition">$10.00</div>` +
	`<div class="order-summary-line-term">Free Shipping:</div><div class="order-summary-line-definition">$0.00</div>` +
	`<div class="order-summary-line-term">Import Fees Deposit</div><div class="order-summary-line-definition">$0.10</div>` +
	`<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">$12.10</div></div>`

var delayedReviewPage = `<!doctype html><html lang="en-ca"><body><div id="panels">` + delayedReviewPanel + `</div>` +
	`<form action="/submitted" method="post" id="submitOrderButtonId"><input type="submit" name="placeYourOrder1"></form>` +
	`<script>const q=Document.prototype.querySelectorAll;let hidden=false;` +
	`Document.prototype.querySelectorAll=function(s){` +
	`if(!hidden&&s==='#submitOrderButtonId input[name="placeYourOrder1"]'){` +
	`hidden=true;const p=document.getElementById('panels'),html=p.innerHTML;p.remove();` +
	`setTimeout(function(){document.body.insertAdjacentHTML('afterbegin','<div id="panels">'+html+'</div>')},300)}` +
	`return q.call(this,s)}</script></body></html>`

var reviewPageByCase = map[string]string{
	"late review panels": delayedReviewPage,
}

func deliveryOption(name, label, rest, price string, checked bool) string {
	attribute := ""
	if checked {
		attribute = " checked"
	}
	return `<div class="a-radio edg-option-in-tango"><label><input type="radio" name="` + name + `" value="option" style="opacity:0"` + attribute + `>` +
		`<span class="a-label a-radio-label"><div class="a-row"><div class="a-column col-delivery-message"><span class="a-text-bold">` + label + `</span> ` + rest + `</div>` +
		`<div class="a-column col-delivery-price">` + price + `</div></div></span></label></div>`
}

func deliveryGroup(name string, options ...string) string {
	return `<span data-action="checkout-select-ship-option-radio"><fieldset class="a-spacing-top-small">` +
		strings.Join(options, "") + `</fieldset></span>`
}

func deliveryBlock(index int, asin string, quantity int, extra string) string {
	return fmt.Sprintf(`<div class="checkout-experience-item-block" id="checkout-item-block-%d">`, index) +
		fmt.Sprintf(`<span hidden data-testid="Item_asin_%d_0_0">%s</span>`, index, asin) +
		fmt.Sprintf(`<fieldset id="lineItemQuantity_%d"><span data-a-selector="inner-value">%d</span></fieldset>`, index, quantity) +
		extra + `</div>`
}

// groupedItem is one item inside a block that Amazon shares between items
// shipping together. Its hidden ASIN follows the container.
func groupedItem(index int, asin, title, price string, quantity int, subscribe string) string {
	return fmt.Sprintf(`<div><div class="a-box lineitem-container"><span class="lineitem-title-text">%s</span>`, title) +
		`<span class="lineitem-price-text">` + price + `</span>` +
		`<p class="lineitem-seller-section"><span>Sold by</span> <a>Amazon.ca</a></p>` +
		fmt.Sprintf(`<fieldset id="lineItemQuantity_%d"><span data-a-selector="inner-value">%d</span></fieldset>`, index, quantity) +
		fmt.Sprintf(`<div id="sns-item-v2-%d"><h3>Subscribe &amp; Save:</h3><label><input type="checkbox"%s> Save 5%% today</label><div id="sns-item-v2-recurrence-period-%d">Delivery every: 2 months</div></div>`, index, subscribe, index) +
		`</div></div>` + fmt.Sprintf(`<span hidden data-testid="Item_asin_0_0_%d">%s</span>`, index, asin)
}

func groupedBlock(items ...string) string {
	return `<div class="checkout-experience-item-block" id="checkout-item-block-0">` +
		deliveryGroup("shared",
			deliveryOption("shared", "Fastest", "Tomorrow, Dec 27", "FREE", false),
			deliveryOption("shared", "Fewer trips", "Monday, Dec 28", "FREE", true)) +
		`<div id="col-item-block-description">` + strings.Join(items, "") + `</div></div>`
}

const deliverySummary = `<div id="subtotals-marketplace-table">` +
	`<div class="order-summary-line-term">Items (3):</div><div class="order-summary-line-definition">$10.00</div>` +
	`<div class="order-summary-line-term">Shipping & Handling:</div><div class="order-summary-line-definition">$0.00</div>` +
	`<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">$12.10</div></div>`

func deliveryPage(blocks ...string) string {
	return `<!doctype html><html lang="en-ca"><body>` + shippingSummary + selectedCardMarkup +
		`<div id="items">` + strings.Join(blocks, "") + `</div>` + deliverySummary +
		`<form action="/submitted" method="post" id="submitOrderButtonId"><input type="submit" name="placeYourOrder1"></form></body></html>`
}

func deliveryScript(script string, blocks ...string) string {
	return strings.Replace(deliveryPage(blocks...), "</body>", "<script>"+script+"</script></body>", 1)
}

func TestCanadianCheckoutDelivery(t *testing.T) {
	t.Parallel()
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
	}
	withShipping := func(page, shipping string) string {
		return strings.Replace(page, `<div class="order-summary-line-term">Shipping & Handling:</div><div class="order-summary-line-definition">$0.00</div>`,
			`<div class="order-summary-line-term">Shipping & Handling:</div><div class="order-summary-line-definition">`+shipping+`</div>`, 1)
	}
	withPromotion := func(page, promotion string) string {
		return strings.Replace(page, `<div class="order-summary-line-term">Order Total:</div>`,
			`<div class="order-summary-line-term">Promotion applied::</div><div class="order-summary-line-definition">`+promotion+`</div>`+
				`<div class="order-summary-line-term">Order Total:</div>`, 1)
	}
	withShippingDiscount := func(page, discount string) string {
		return strings.Replace(page, `<div class="order-summary-line-term">Order Total:</div>`,
			`<div class="order-summary-line-term">Free Shipping:</div><div class="order-summary-line-definition">`+discount+`</div>`+
				`<div class="order-summary-line-term">Order Total:</div>`, 1)
	}
	withTotal := func(page, total string) string {
		return strings.Replace(page, `<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">$12.10</div>`,
			`<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">`+total+`</div>`, 1)
	}
	withReward := func(page, reward string) string {
		return strings.Replace(page, `<div class="order-summary-line-term">Order Total:</div>`,
			`<div class="order-summary-line-term">No-Rush Reward:</div><div class="order-summary-line-definition">`+reward+`</div>`+
				`<div class="order-summary-line-term">Order Total:</div>`, 1)
	}
	noRushPage := deliveryPage(
		deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
			deliveryOption("ship-a", "Fastest", "Today", "FREE", false),
			deliveryOption("ship-a", "No-Rush", "Saturday, Jan 2", "FREE", true))),
		deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
			deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
	)
	standardPage := deliveryPage(
		deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
			deliveryOption("ship-a", "Fastest", "Today 5 p.m. - 10 p.m.", "FREE", true),
			deliveryOption("ship-a", "Monday", "Jan 5", "$5.99", false))),
		deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
			deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", false),
			deliveryOption("ship-b", "Wednesday", "Jan 6", "FREE", true))),
	)
	withSubscriptionSaving := func(page, saving string) string {
		return strings.Replace(page, `<div class="order-summary-line-term">Order Total:</div>`,
			`<div class="order-summary-line-term">Subscription saving:</div><div class="order-summary-line-definition">`+saving+`</div>`+
				`<div class="order-summary-line-term">Order Total:</div>`, 1)
	}
	gummies := groupedItem(0, "B000ABC123", "Gummies", "$16.82 ($0.19 / count)", 1, "")
	iron := groupedItem(1, "B000DEF456", "Iron", "$11.29", 2, "")
	for _, tc := range []struct {
		name         string
		page         string
		lines        []Line
		choices      []Choice
		wantErr      error
		wantTotal    int
		wantShipping int
		shippingSet  bool
		check        func(t *testing.T, quote Quote)
	}{
		{
			name: "two shipments keep preselection when no choice is given",
			page: standardPage,
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected.Label != "Fastest Today 5 p.m. - 10 p.m." ||
					quote.Shipments[1].Selected.Label != "Wednesday Jan 6" || quote.Shipments[0].Selected.PriceCents != 0 {
					t.Fatalf("want two shipments keeping their preselected options, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "two shipments select the chosen option and its price",
			page: withShipping(deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
			), "$5.99"),
			choices: []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Monday Jan 5", 599}}},
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected != (Option{"Monday Jan 5", 599}) ||
					quote.Shipments[1].Selected != (Option{"Tuesday Jan 5", 0}) {
					t.Fatalf("want Monday Jan 5 at 599 cents selected and Tuesday Jan 5 at 0 cents, got %+v", quote.Shipments)
				}
			},
		},
		{
			name:    "missing option fails",
			page:    standardPage,
			choices: []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Sunday Jan 4", 0}}},
			wantErr: errVerification,
		},
		{
			name:    "unknown shipment fails",
			page:    standardPage,
			choices: []Choice{{ASINs: []string{"B000ABC123", "B000DEF456"}, Option: Option{"Fastest Today", 0}}},
			wantErr: errDeliveryChoice,
		},
		{
			name: "duplicate options fail",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true),
					deliveryOption("shared", "Fastest", "Today", "FREE", false)))),
			wantErr: errVerification,
		},
		{
			name: "hidden trial and prime sign-up options are not offered",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Start your free trial", "Prime", "FREE", false),
					deliveryOption("ship-a", "Prime sign-up", "Save on delivery", "FREE", false),
					deliveryOption("ship-a", "Choose a delivery day", "Pick one", "FREE", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			check: func(t *testing.T, quote Quote) {
				options := quote.Shipments[0].Options
				if len(options) != 1 || options[0].Label != "Fastest Today" {
					t.Fatalf("want only the Fastest Today option offered, got %+v", options)
				}
			},
		},
		{
			name: "radios inside one block while the other block has none fails",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, "")),
			wantErr: errVerification,
		},
		{
			name: "radios inside two blocks while a sibling block has none fails",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true),
					deliveryOption("shared", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true),
					deliveryOption("shared", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(2, "B000GHI789", 1, "")),
			lines: []Line{
				{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
				{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
				{Item: Item{ASIN: "B000GHI789"}, Quantity: 1},
			},
			wantErr: errVerification,
		},
		{
			name: "paid no-choice shipment is accepted",
			page: withShipping(deliveryPage(deliveryBlock(0, "B000ABC123", 1, ""), deliveryBlock(1, "B000DEF456", 2, "")), "$4.99"),
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected.Label != "" || quote.Shipments[1].Selected.Label != "" {
					t.Fatalf("want two shipments with no offered options, got %+v", quote.Shipments)
				}
			},
		},
		{
			name:         "paid shipping without a choice reports its shipping charge",
			page:         withShipping(deliveryPage(deliveryBlock(0, "B000ABC123", 1, ""), deliveryBlock(1, "B000DEF456", 2, "")), "$6.99"),
			wantShipping: 699,
			shippingSet:  true,
			check: func(t *testing.T, quote Quote) {
				if quote.Shipments[0].Selected.PriceCents != 0 || quote.ShippingCents != 699 {
					t.Fatalf("want shipping 699 cents with a zero-price no-choice shipment, got shipping %d and shipment %+v", quote.ShippingCents, quote.Shipments[0])
				}
			},
		},
		{
			name:         "free shipping reports a zero shipping charge",
			page:         withShipping(standardPage, "$0.00"),
			wantShipping: 0,
			shippingSet:  true,
		},
		{
			name:         "free shipping discount covers the paid shipping charge",
			page:         withTotal(withShippingDiscount(withShipping(standardPage, "$6.99"), "-$6.99"), "$19.09"),
			wantTotal:    1909,
			wantShipping: 0,
			shippingSet:  true,
		},
		{
			name: "partial shipping discount subtracts from the shipping charge",
			page: withTotal(withShippingDiscount(withShipping(deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Monday", "Jan 5", "$4.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
			), "$6.99"), "-$2.00"), "$14.99"),
			choices:      []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Monday Jan 5", 499}}},
			wantTotal:    1499,
			wantShipping: 499,
			shippingSet:  true,
		},
		{
			name:    "shipping discount larger than the shipping charge fails",
			page:    withTotal(withShippingDiscount(withShipping(standardPage, "$2.00"), "-$6.99"), "$17.09"),
			wantErr: errVerification,
		},
		{
			name: "missing shipping and discount rows fail on Canadian checkout",
			page: strings.Replace(deliveryPage(deliveryBlock(0, "B000ABC123", 1, ""), deliveryBlock(1, "B000DEF456", 2, "")),
				`<div class="order-summary-line-term">Shipping & Handling:</div><div class="order-summary-line-definition">$0.00</div>`, "", 1),
			wantErr: errVerification,
		},
		{
			name:      "promotion row reconciles the total without changing the shipping check",
			page:      withTotal(withPromotion(standardPage, "-$1.18"), "$10.92"),
			wantTotal: 1092,
		},
		{
			name: "promotion row is not subtracted from a chosen shipping charge",
			page: withTotal(withPromotion(withShipping(deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
			), "$5.99"), "-$1.18"), "$14.81"),
			choices:   []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Monday Jan 5", 599}}},
			wantTotal: 1481,
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected != (Option{"Monday Jan 5", 599}) {
					t.Fatalf("want Monday Jan 5 at 599 cents selected, got %+v", quote.Shipments)
				}
			},
		},
		{
			name:    "promotion row does not discount the shipping charge",
			page:    withPromotion(withShipping(standardPage, "$1.00"), "-$1.00"),
			wantErr: context.DeadlineExceeded,
		},
		{
			name:      "free shipping discount row reconciles paid shipping to free delivery",
			page:      withTotal(withShippingDiscount(withShipping(standardPage, "$6.99"), "-$6.99"), "$19.09"),
			wantTotal: 1909,
		},
		{
			name:    "free shipping discount below the paid shipping charge fails",
			page:    withTotal(withShippingDiscount(withShipping(standardPage, "$6.99"), "-$2.00"), "$17.09"),
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "shared radio group covers both blocks",
			page: deliveryPage(deliveryBlock(0, "B000ABC123", 1, deliveryGroup("shared",
				deliveryOption("shared", "Fastest", "Today", "FREE", true),
				deliveryOption("shared", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true),
					deliveryOption("shared", "Monday", "Jan 5", "$5.99", false)))),
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 1 || len(quote.Shipments[0].ASINs) != 2 || len(quote.Shipments[0].Options) != 2 {
					t.Fatalf("want one shipment covering both ASINs with two options, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "radios beside the blocks under a shipment wrapper cover both blocks",
			page: deliveryPage(`<div class="shipment-wrapper">` +
				deliveryBlock(0, "B000ABC123", 1, "") +
				deliveryBlock(1, "B000DEF456", 2, "") +
				deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true),
					deliveryOption("shared", "Monday", "Jan 5", "$5.99", false)) + `</div>`),
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 1 || len(quote.Shipments[0].ASINs) != 2 || len(quote.Shipments[0].Options) != 2 ||
					quote.Shipments[0].Selected != (Option{"Fastest Today", 0}) {
					t.Fatalf("want the wrapper radios mapped to both blocks as one shipment, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "items shipping together share one block",
			page: withSubscriptionSaving(deliveryPage(groupedBlock(gummies, iron)), "-$0.59"),
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 1 || len(quote.Shipments[0].ASINs) != 2 || len(quote.Shipments[0].Options) != 2 ||
					quote.Shipments[0].Selected != (Option{"Fewer trips Monday, Dec 28", 0}) {
					t.Fatalf("want one shipment with both items, got %+v", quote.Shipments)
				}
				if len(quote.Items) != 2 || quote.Items[0].Title != "Gummies" || quote.Items[0].Seller != "Amazon.ca" ||
					quote.Items[0].PriceCents == nil || *quote.Items[0].PriceCents != 1682 || quote.Items[1].Title != "Iron" || quote.Items[1].Quantity != 2 {
					t.Fatalf("wrong item details %+v", quote.Items)
				}
			},
		},
		{
			name:    "items shipping together take another delivery option",
			page:    deliveryPage(groupedBlock(gummies, iron)),
			choices: []Choice{{ASINs: []string{"B000DEF456", "B000ABC123"}, Option: Option{"Fastest Tomorrow, Dec 27", 0}}},
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 1 || quote.Shipments[0].Selected != (Option{"Fastest Tomorrow, Dec 27", 0}) {
					t.Fatalf("want the chosen option for both items, got %+v", quote.Shipments)
				}
			},
		},
		{
			name:    "wrong quantity inside a shared block fails",
			page:    deliveryPage(groupedBlock(gummies, groupedItem(1, "B000DEF456", "Iron", "$11.29", 3, ""))),
			wantErr: errVerification,
		},
		{
			name:    "extra item inside a shared block fails",
			page:    deliveryPage(groupedBlock(gummies, iron, groupedItem(2, "B000GHI789", "Other", "$1.00", 1, ""))),
			wantErr: errVerification,
		},
		{
			name:    "unpaired item inside a shared block fails",
			page:    deliveryPage(groupedBlock(gummies, `<span hidden data-testid="Item_asin_0_0_1">B000DEF456</span>`)),
			wantErr: errVerification,
		},
		{
			name:    "subscription saving with a ticked subscription fails",
			page:    withSubscriptionSaving(deliveryPage(groupedBlock(gummies, groupedItem(1, "B000DEF456", "Iron", "$11.29", 2, " checked"))), "-$0.59"),
			wantErr: errVerification,
		},
		{
			name:    "positive subscription row fails",
			page:    withSubscriptionSaving(deliveryPage(groupedBlock(gummies, iron)), "$0.59"),
			wantErr: errVerification,
		},
		{
			name: "two equal options in one block of a shared group fail",
			page: deliveryPage(deliveryBlock(0, "B000ABC123", 1, deliveryGroup("shared",
				deliveryOption("shared", "Fastest", "Today", "FREE", true),
				deliveryOption("shared", "Fastest", "Today", "FREE", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("shared",
					deliveryOption("shared", "Fastest", "Today", "FREE", true),
					deliveryOption("shared", "Monday", "Jan 5", "$5.99", false)))),
			wantErr: errVerification,
		},
		{
			name:    "choice for a shipment with no radio fails",
			page:    deliveryPage(deliveryBlock(0, "B000ABC123", 1, ""), deliveryBlock(1, "B000DEF456", 2, "")),
			choices: []Choice{{ASINs: []string{"B000DEF456"}, Option: Option{"Fastest Today", 0}}},
			wantErr: errDeliveryChoice,
		},
		{
			name: "choosing an option updates shipping and total late",
			page: deliveryScript(`document.querySelectorAll('input[name="ship-a"]')[1].addEventListener('click', function() { `+
				`setTimeout(function() { `+
				`document.querySelectorAll('.order-summary-line-definition')[1].textContent = '$5.99'; `+
				`document.querySelectorAll('.order-summary-line-definition')[2].textContent = '$18.09' }, 600) })`,
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			choices:   []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Monday Jan 5", 599}}},
			wantTotal: 1809,
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected != (Option{"Monday Jan 5", 599}) {
					t.Fatalf("want Monday at 599 cents selected in the fresh quote, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "loading marker delays the quote until it clears",
			page: strings.Replace(deliveryScript(`setTimeout(function() { `+
				`document.getElementById('spc-loading').remove(); `+
				`document.querySelector('.order-summary-line-term').textContent = 'Items (3):' }, 600)`,
				deliveryBlock(0, "B000ABC123", 1, ""), deliveryBlock(1, "B000DEF456", 2, "")),
				`<div class="order-summary-line-term">Items (3):</div>`,
				`<div class="order-summary-line-term">Items Loading:</div><div id="spc-loading">Loading</div>`, 1),
			wantTotal: 1210,
		},
		{
			name: "total changing between settle reads is not accepted",
			page: deliveryScript(`window.addEventListener('DOMContentLoaded', function() { `+
				`const defs=document.querySelectorAll('.order-summary-line-definition'), total=defs[defs.length-1]; `+
				`let n=10; Object.defineProperty(total, 'innerText', {get: function() { n++; return '$12.' + n }, set: function() {}}) })`,
				deliveryBlock(0, "B000ABC123", 1, ""), deliveryBlock(1, "B000DEF456", 2, "")),
			wantErr: context.DeadlineExceeded,
		},
		{
			name:    "ambiguous visible delivery messages fail",
			page:    strings.Replace(standardPage, "FREE</div>", "FREE</div>"+`<div class="col-delivery-message">Later</div>`, 1),
			wantErr: errVerification,
		},
		{
			name:    "ambiguous visible delivery prices fail",
			page:    strings.Replace(standardPage, "$5.99</div>", "$5.99</div>"+`<div class="col-delivery-price">$9.99</div>`, 1),
			wantErr: errVerification,
		},
		{
			name: "hidden delivery copies do not mask the visible option",
			page: strings.Replace(standardPage, `<div class="a-column col-delivery-message">`,
				`<div hidden class="col-delivery-message"><span class="a-text-bold">Later</span></div>`+
					`<div hidden class="col-delivery-price">$9.99</div><div class="a-column col-delivery-message">`, 1),
			check: func(t *testing.T, quote Quote) {
				if quote.Shipments[0].Selected != (Option{"Fastest Today 5 p.m. - 10 p.m.", 0}) {
					t.Fatalf("want the visible Fastest option, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "hidden delivery no-rush copy cannot justify a reward",
			page: withReward(strings.Replace(standardPage, `<div class="a-column col-delivery-message">`,
				`<div hidden class="col-delivery-message"><span class="a-text-bold">No-Rush</span></div><div class="a-column col-delivery-message">`, 1), "-$1.18"),
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "checked option with unparsable price fails",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "see details", true))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			wantErr: errVerification,
		},
		{
			name: "stale shipping row waits for the page to settle",
			page: withShipping(deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
			), "$5.00"),
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "recurring every month wording fails",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, `<p>Delivered to you every month</p>`)),
			wantErr: errVerification,
		},
		{
			name: "unknown radio group outside the shipments fails",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
				deliveryGroup("stray",
					deliveryOption("stray", "Later", "Jan 9", "FREE", true))),
			wantErr: errVerification,
		},
		{
			name: "transparent radio keeps its option readable",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					`<div class="edg-option-in-tango" style="position:relative"><input type="radio" name="ship-a" checked `+
						`style="opacity:0;position:absolute"><span class="a-label"><div class="a-row">`+
						`<div class="a-column col-delivery-message"><span class="a-text-bold">Fastest</span> Today</div>`+
						`<div class="a-column col-delivery-price">FREE</div></div></span></div>`)),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || len(quote.Shipments[0].Options) != 1 ||
					quote.Shipments[0].Selected != (Option{"Fastest Today", 0}) {
					t.Fatalf("want the transparent-radio option Fastest offered and selected, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "chosen no-rush option accepts its negative reward row",
			page: withReward(noRushPage, "-$1.18"),
			check: func(t *testing.T, quote Quote) {
				if quote.Shipments[0].Selected.Label != "No-Rush Saturday, Jan 2" {
					t.Fatalf("want the No-Rush option selected, got %+v", quote.Shipments[0].Selected)
				}
			},
		},
		{
			name:    "no-rush reward row without a chosen no-rush option waits for the summary",
			page:    withReward(standardPage, "-$1.18"),
			wantErr: context.DeadlineExceeded,
		},
		{
			name: "switching away from no-rush waits for the late reward row removal",
			page: withReward(deliveryScript(`function drop() { `+
				`const term=[...document.querySelectorAll('.order-summary-line-term')].find(el => el.textContent === 'No-Rush Reward:'); `+
				`if (term) { term.nextElementSibling.remove(); term.remove() } }; `+
				`document.querySelectorAll('input[name="ship-a"]')[0].addEventListener('click', function() { setTimeout(drop, `+
				fmt.Sprint(checkoutDelayMS)+`) })`,
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", false),
					deliveryOption("ship-a", "No-Rush", "Saturday, Jan 2", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))), "-$1.18"),
			choices:   []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Fastest Today", 0}}},
			wantTotal: 1210,
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected != (Option{"Fastest Today", 0}) {
					t.Fatalf("want Fastest selected after the No-Rush reward row cleared, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "switching to no-rush accepts a late reward row and its total",
			page: deliveryScript(`function add() { `+
				`const total=[...document.querySelectorAll('.order-summary-line-term')].find(el => el.textContent === 'Order Total:'); `+
				`document.querySelectorAll('.order-summary-line-definition')[2].textContent = '$10.92'; `+
				`total.insertAdjacentHTML('beforebegin', '<div class="order-summary-line-term">No-Rush Reward:</div><div class="order-summary-line-definition">-$1.18</div>') }`+
				`document.querySelectorAll('input[name="ship-a"]')[1].addEventListener('click', function() { setTimeout(add, `+
				fmt.Sprint(checkoutDelayMS)+`) })`,
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "No-Rush", "Saturday, Jan 2", "FREE", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			choices:   []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"No-Rush Saturday, Jan 2", 0}}},
			wantTotal: 1092,
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || quote.Shipments[0].Selected != (Option{"No-Rush Saturday, Jan 2", 0}) {
					t.Fatalf("want No-Rush selected after its late reward row appeared, got %+v", quote.Shipments)
				}
			},
		},
		{
			name:    "two no-rush reward rows fail",
			page:    withReward(withReward(standardPage, "-$1.18"), "-$1.18"),
			wantErr: errVerification,
		},
		{
			name:    "chosen no-rush option rejects a positive reward row",
			page:    withReward(noRushPage, "$1.18"),
			wantErr: errVerification,
		},
		{
			name: "option grouped by a sibling label is offered",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					`<div class="a-radio"><input type="radio" id="opt-fast" name="ship-a" checked style="opacity:0">`+
						`<label for="opt-fast"><div class="a-row"><div class="a-column col-delivery-message"><span class="a-text-bold">Fastest</span> Today</div>`+
						`<div class="a-column col-delivery-price">FREE</div></div></label></div>`,
					`<div class="a-radio"><input type="radio" id="opt-mon" name="ship-a" style="opacity:0">`+
						`<label for="opt-mon"><div class="a-row"><div class="a-column col-delivery-message"><span class="a-text-bold">Monday</span> Jan 5</div>`+
						`<div class="a-column col-delivery-price">$5.99</div></div></label></div>`)),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			check: func(t *testing.T, quote Quote) {
				if len(quote.Shipments) != 2 || len(quote.Shipments[0].Options) != 2 || quote.Shipments[0].Selected.Label != "Fastest Today" {
					t.Fatalf("want both sibling-labelled options offered with Fastest selected, got %+v", quote.Shipments)
				}
			},
		},
		{
			name: "countdown text is left out of the option label",
			page: deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today Order within 5 hrs 3 mins", "FREE", true))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))),
			check: func(t *testing.T, quote Quote) {
				if quote.Shipments[0].Selected != (Option{"Fastest Today", 0}) {
					t.Fatalf("want the countdown left out of the label Fastest Today, got %+v", quote.Shipments[0].Selected)
				}
			},
		},
		{
			name: "changing countdown still matches the chosen option",
			page: withShipping(deliveryScript(`const monday=document.querySelectorAll('.col-delivery-message')[1]; let minutes=3; `+
				`Object.defineProperty(monday, 'innerText', {get: function() { minutes++; return 'Monday Jan 5 Order within 5 hrs ' + minutes + ' mins' }})`,
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Monday", "Jan 5", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))), "$5.99"),
			choices: []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Monday Jan 5", 599}}},
			check: func(t *testing.T, quote Quote) {
				if quote.Shipments[0].Selected != (Option{"Monday Jan 5", 599}) {
					t.Fatalf("want Monday Jan 5 at 599 cents selected while the countdown changed, got %+v", quote.Shipments[0].Selected)
				}
			},
		},
		{
			name: "changed date at the same price fails",
			page: withShipping(deliveryPage(
				deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
					deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
					deliveryOption("ship-a", "Monday", "Jan 6", "$5.99", false))),
				deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
					deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true)))), "$5.99"),
			choices: []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Monday", 599}}},
			wantErr: errVerification,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			b.limits.step = 3 * time.Second
			cart := &cartServer{checkoutPath: "/checkout/p/test/spc"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				switch r.URL.Path {
				case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy", "/change", "/move-back":
					cart.ServeHTTP(w, r)
				case "/dp/B000ABC123", "/dp/B000DEF456", "/dp/B000GHI789":
					asin := strings.TrimPrefix(r.URL.Path, "/dp/")
					page := strings.Replace(fixture, `name="ASIN" type="hidden" value="B000ABC123"`, `name="ASIN" type="hidden" value="`+asin+`"`, 1)
					io.WriteString(w, strings.Replace(page, "'/cart'", "'/cart?asin="+asin+"'", 1))
				case "/cart":
					asin := r.URL.Query().Get("asin")
					if asin == "" {
						asin = "B000ABC123"
					}
					cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
						return append(rows, cartFixtureRow{id: "ROWADDED" + asin, asin: asin, quantity: 1, selected: true})
					})
					http.Redirect(w, r, cartPath, http.StatusSeeOther)
				case "/checkout/p/test/spc":
					io.WriteString(w, tc.page)
				case "/submitted":
					t.Error("preview submitted a purchase")
				}
			}))
			defer server.Close()
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			orderLines := tc.lines
			if orderLines == nil {
				orderLines = lines
			}
			quote, err := b.Quote(ctx, Pair{savedAddress, "Example MasterCard® •••• 1234"}, orderLines, tc.choices)
			if tc.wantErr != nil {
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("want error matching %v for %s, got %v", tc.wantErr, tc.name, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("preview for %s returned %v, want no error", tc.name, err)
			}
			wantTotal := tc.wantTotal
			if wantTotal == 0 {
				wantTotal = 1210
			}
			if quote.TotalCents != wantTotal {
				t.Fatalf("want total %d cents for %s, got %d", wantTotal, tc.name, quote.TotalCents)
			}
			if tc.shippingSet && quote.ShippingCents != tc.wantShipping {
				t.Fatalf("want shipping %d cents for %s, got %d", tc.wantShipping, tc.name, quote.ShippingCents)
			}
			if tc.check != nil {
				tc.check(t, quote)
			}
		})
	}
}

func TestSubmitRespectsTotalCeiling(t *testing.T) {
	t.Parallel()
	page := deliveryPage(
		deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
			deliveryOption("ship-a", "Fastest", "Today", "FREE", true))),
		deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
			deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
	)
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
	}
	for _, tc := range []struct {
		name       string
		maxCents   int
		wantErr    bool
		wantSubmit int32
	}{
		{"ceiling below total does not submit", 1209, true, 0},
		{"ceiling at total submits once", 1210, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			var submits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/submitted" {
					submits.Add(1)
					io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, page)
			}))
			t.Cleanup(server.Close)
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/checkout/p/test/spc"})
			if err != nil {
				t.Fatal(err)
			}
			s := session{
				page: p, browser: b,
				pair:  Pair{savedAddress, "Example MasterCard® •••• 1234"},
				lines: lines,
			}
			defer s.close()
			review, err := s.readReview()
			if err != nil {
				t.Fatal(err)
			}
			confirmed := Quote{TotalCents: tc.maxCents, Shipments: review.quote.Shipments}
			approved, err := review.approve(lines, nil, &confirmed)
			var value string
			if err == nil {
				value, err = s.stepArg("submit", string(approved))
			}
			if (err != nil) != tc.wantErr || (!tc.wantErr && value != "1210") {
				t.Fatalf("want submit result %q with error %v for ceiling %d, got %q, %v", "1210", tc.wantErr, tc.maxCents, value, err)
			}
			if tc.wantErr && !errors.Is(err, errVerification) {
				t.Fatalf("want errVerification for the higher total, got %v", err)
			}
			if tc.wantSubmit > 0 {
				deadline := time.Now().Add(3 * time.Second)
				for submits.Load() < tc.wantSubmit && time.Now().Before(deadline) {
					if err := p.WaitDOMStable(20*time.Millisecond, 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			if submits.Load() != tc.wantSubmit {
				t.Fatalf("want %d submissions for ceiling %d, got %d", tc.wantSubmit, tc.maxCents, submits.Load())
			}
		})
	}
}

func TestSubmitRequiresConfirmedQuote(t *testing.T) {
	t.Parallel()
	page := deliveryPage(
		deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
			deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
			deliveryOption("ship-a", "Monday", "Jan 5", "$5.99", false))),
		deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
			deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))),
	)
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
	}
	shipmentA := Shipment{
		ASINs:    []string{"B000ABC123"},
		Options:  []Option{{"Fastest Today", 0}, {"Monday Jan 5", 599}},
		Selected: Option{"Fastest Today", 0},
	}
	shipmentB := Shipment{ASINs: []string{"B000DEF456"}, Options: []Option{{"Tuesday Jan 5", 0}}, Selected: Option{"Tuesday Jan 5", 0}}
	for _, tc := range []struct {
		name       string
		quoted     []Shipment
		maxCents   int
		wantErr    bool
		wantSubmit int32
	}{
		{"matching quote submits", []Shipment{shipmentA, shipmentB}, 1210, false, 1},
		{"total above quote does not submit", []Shipment{shipmentA, shipmentB}, 1209, true, 0},
		{"shipment with other ASINs does not submit", []Shipment{
			{ASINs: []string{"B000ABC123", "B000OTHER77"}, Options: shipmentA.Options, Selected: shipmentA.Selected},
			shipmentB,
		}, 1210, true, 0},
		{"changed selected option does not submit", []Shipment{
			{ASINs: shipmentA.ASINs, Options: shipmentA.Options, Selected: Option{"Monday Jan 5", 599}}, shipmentB,
		}, 1210, true, 0},
		{"option no longer offered does not submit", []Shipment{
			{ASINs: shipmentA.ASINs, Options: []Option{{"Fastest Today", 0}, {"Monday Jan 5", 599}, {"Express Jan 9", 999}}, Selected: Option{"Fastest Today", 0}}, shipmentB,
		}, 1210, true, 0},
		{"changed date at the same price does not submit", []Shipment{
			{ASINs: shipmentA.ASINs, Options: []Option{{"Fastest Today", 0}, {"Monday Jan 6", 599}}, Selected: Option{"Monday Jan 6", 599}}, shipmentB,
		}, 1210, true, 0},
		{"quote missing page shipment does not submit", []Shipment{shipmentA}, 1210, true, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			var submits atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/submitted" {
					submits.Add(1)
					io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				io.WriteString(w, page)
			}))
			t.Cleanup(server.Close)
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/checkout/p/test/spc"})
			if err != nil {
				t.Fatal(err)
			}
			s := session{
				page: p, browser: b,
				pair:  Pair{savedAddress, "Example MasterCard® •••• 1234"},
				lines: lines,
			}
			defer s.close()
			review, err := s.readReview()
			if err != nil {
				t.Fatal(err)
			}
			confirmed := Quote{TotalCents: tc.maxCents, Shipments: tc.quoted}
			approved, err := review.approve(lines, nil, &confirmed)
			var value string
			if err == nil {
				value, err = s.stepArg("submit", string(approved))
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("want error %v for %s, got %v with value %q", tc.wantErr, tc.name, err, value)
			}
			if tc.wantErr && !errors.Is(err, errVerification) {
				t.Fatalf("want errVerification for %s, got %v", tc.name, err)
			}
			if tc.wantSubmit > 0 {
				deadline := time.Now().Add(3 * time.Second)
				for submits.Load() < tc.wantSubmit && time.Now().Before(deadline) {
					if err := p.WaitDOMStable(20*time.Millisecond, 0); err != nil {
						t.Fatal(err)
					}
				}
			}
			if submits.Load() != tc.wantSubmit {
				t.Fatalf("want %d submissions for %s, got %d", tc.wantSubmit, tc.name, submits.Load())
			}
		})
	}
}

func TestPlaceAppliesConfirmedDeliveryOption(t *testing.T) {
	t.Parallel()
	b := testBrowser(t)
	page := deliveryPage(
		deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
			deliveryOption("ship-a", "Fastest", "Today", "FREE", true),
			strings.Replace(deliveryOption("ship-a", "Tuesday", "Jan 5", "FREE", false),
				`name="ship-a"`, `name="ship-a" onclick="document.querySelector('[name=ship-a-pick]').value='Tuesday'"`, 1))),
		deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
			deliveryOption("ship-b", "Wednesday", "Jan 6", "FREE", true))),
	)
	page = strings.Replace(page, `<form action="/submitted" method="post" id="submitOrderButtonId">`,
		`<form action="/submitted" method="post" id="submitOrderButtonId"><input type="hidden" name="ship-a-pick">`, 1)
	var submits atomic.Int32
	var picked atomic.Value
	cart := &cartServer{checkoutPath: "/checkout/p/test/spc"}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy", "/change", "/move-back":
			cart.ServeHTTP(w, r)
		case "/dp/B000ABC123", "/dp/B000DEF456":
			asin := strings.TrimPrefix(r.URL.Path, "/dp/")
			product := strings.Replace(fixture, `name="ASIN" type="hidden" value="B000ABC123"`, `name="ASIN" type="hidden" value="`+asin+`"`, 1)
			io.WriteString(w, strings.Replace(product, "'/cart'", "'/cart?asin="+asin+"'", 1))
		case "/cart":
			asin := r.URL.Query().Get("asin")
			if asin == "" {
				asin = "B000ABC123"
			}
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				return append(rows, cartFixtureRow{id: "ROWADDED" + asin, asin: asin, quantity: 1, selected: true})
			})
			http.Redirect(w, r, cartPath, http.StatusSeeOther)
		case "/checkout/p/test/spc":
			io.WriteString(w, page)
		case "/submitted":
			submits.Add(1)
			_ = r.ParseForm()
			picked.Store(r.PostForm.Get("ship-a-pick"))
			io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
		case "/gp/your-account/order-history":
			io.WriteString(w, `<span>0 orders placed in the past 3 months</span>`)
		}
	}))
	defer server.Close()
	b.origin = server.URL
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
	}
	quote := Quote{
		TotalCents: 1210,
		Shipments: []Shipment{
			{
				ASINs:    []string{"B000ABC123"},
				Options:  []Option{{"Fastest Today", 0}, {"Tuesday Jan 5", 0}},
				Selected: Option{"Tuesday Jan 5", 0},
			},
			{
				ASINs:    []string{"B000DEF456"},
				Options:  []Option{{"Wednesday Jan 6", 0}},
				Selected: Option{"Wednesday Jan 6", 0},
			},
		},
	}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	got, err := b.Place(ctx, Pair{savedAddress, "Example MasterCard® •••• 1234"}, lines, quote)
	if err != nil || got != "123-1234567-7654321" {
		t.Fatalf("want order 123-1234567-7654321, got %q, %v", got, err)
	}
	if submits.Load() != 1 || picked.Load() != "Tuesday" {
		t.Fatalf("want one submission after the confirmed Tuesday option was applied, got %d submissions with %v selected", submits.Load(), picked.Load())
	}
}

func TestPlaceRejectsMissingQuote(t *testing.T) {
	t.Parallel()
	b := &Browser{}
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}
	for _, quote := range []Quote{
		{},
		{TotalCents: 0, Shipments: []Shipment{{ASINs: []string{"B000ABC123"}}}},
		{TotalCents: 1210},
	} {
		if _, err := b.Place(t.Context(), Pair{}, lines, quote); !errors.Is(err, errQuoteRequired) {
			t.Fatalf("want errQuoteRequired for quote %+v without opening a browser, got %v", quote, err)
		}
	}
}

func TestPlaceRejectsShipmentOutsideOrder(t *testing.T) {
	t.Parallel()
	b := &Browser{}
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}
	quote := Quote{TotalCents: 1210, Shipments: []Shipment{{ASINs: []string{"B000DEF456"}}}}
	if _, err := b.Place(t.Context(), Pair{}, lines, quote); err == nil || errors.Is(err, errDeliveryChoice) {
		t.Fatalf("want the shipment outside the order refused before the delivery check without opening a browser, got %v", err)
	}
}

func TestPlaceRejectsOptionNotInConfirmedQuote(t *testing.T) {
	t.Parallel()
	b := &Browser{}
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}
	quote := Quote{TotalCents: 1210, Shipments: []Shipment{{
		ASINs:    []string{"B000ABC123"},
		Options:  []Option{{"Fastest Today", 0}},
		Selected: Option{"Monday Jan 5", 0},
	}}}
	if _, err := b.Place(t.Context(), Pair{}, lines, quote); !errors.Is(err, errDeliveryChoice) {
		t.Fatalf("want errDeliveryChoice for an option the confirmed quote does not offer, got %v", err)
	}
}

func TestCanadianCheckout(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, old, replacement, address, card, pay string
		allow                                      bool
		wantErr                                    string
	}{
		{"local dollars", "", "", "", "", "", true, ""},
		{"strict currency", "", "", "", "", "", false, "failed preview verification"},
		{"foreign currency", "Items (3):", "Items (3): USD", "", "", "", true, "failed preview verification"},
		{"conversion", "</body>", "<div id=checkout-currency-converter-footer>Conversion available</div></body>", "", "", "", true, "failed preview verification"},
		{"other locale", "en-ca", "en-us", "", "", "", true, "failed preview verification"},
		{"wrong item", "B000ABC123", "B000ABC124", "", "", "", true, "failed preview verification"},
		{"wrong quantity", `<fieldset id="lineItemQuantity_2"><span data-a-selector="inner-value">2</span></fieldset>`, `<fieldset id="lineItemQuantity_2"><span data-a-selector="inner-value">3</span></fieldset>`, "", "", "", true, "failed preview verification"},
		{"extra item", `</body>`, `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_2_0_0">B000GHI789</span><fieldset id="lineItemQuantity_3"><span data-a-selector="inner-value">1</span></fieldset></div></body>`, "", "", "", true, "failed preview verification"},
		{"id outside item", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span><div class="checkout-experience-item-block">`, "", "", "", true, "failed preview verification"},
		{"late item", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, mutateAfterFirstQuery(`[data-testid^="Item_asin_"]`, `const b=document.querySelector('.checkout-experience-item-block'),e=document.createElement('span');e.hidden=true;e.dataset.testid='Item_asin_0_0_0';e.textContent='B000ABC123';b.appendChild(e);`), "", "", "", true, ""},
		{"late line", "<div class=\"checkout-experience-item-block\"><span hidden data-testid=\"Item_asin_0_0_0\">B000ABC123</span>\n<fieldset id=\"lineItemQuantity_1\"><span data-a-selector=\"inner-value\">1</span></fieldset></div>", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>` + mutateAfterFirstQuery(`.checkout-experience-item-block`, `const d=document.createElement('div');d.className='checkout-experience-item-block';d.innerHTML='<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset>';d.prepend(document.querySelector('[data-testid^="Item_asin_"]'));document.body.append(d);`), "", "", "", true, ""},
		{"late quantity", `<fieldset id="lineItemQuantity_1"><span data-a-selector="inner-value">1</span></fieldset>`, `<fieldset id="lineItemQuantity_1"></fieldset><script>setTimeout(function(){document.getElementById('lineItemQuantity_1').innerHTML='<span data-a-selector="inner-value">1</span>'},600)</script>`, "", "", "", true, ""},
		{"missing item", `<span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, "", "", "", "", true, "waiting for preview: context deadline exceeded"},
		{"missing ordered block", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_1_0_0">B000DEF456</span>
<fieldset id="lineItemQuantity_2"><span data-a-selector="inner-value">2</span></fieldset></div>`, "", "", "", "", true, "waiting for preview: context deadline exceeded"},
		{"duplicate item ids", `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span>`, `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_0_0_0">B000ABC123</span><span hidden data-testid="Item_asin_0_0_1">B000ABC123</span>`, "", "", "", true, "failed preview verification: items in one shipment do not pair up"},
		{"duplicate line", "B000DEF456", "B000ABC123", "", "", "", true, "failed preview verification"},
		{"duplicate extra block", `</body>`, `<div class="checkout-experience-item-block"><span hidden data-testid="Item_asin_2_0_0">B000ABC123</span><fieldset id="lineItemQuantity_3"><span data-a-selector="inner-value">1</span></fieldset></div></body>`, "", "", "", true, "failed preview verification"},
		{"wrong address", "32 Main", "32 Main Unit B", "", "", "", true, "failed preview verification"},
		{"unsaved address", "", "", "Alex 99 Other Toronto", "", "", true, ErrAddressUnmatched.Error() + ": 0 of 1 fit"},
		{"name only", "", "", "sa balay ni alex", "", "", true, ""},
		{"street only", "", "", "32 main st", "", "", true, ErrAddressUnmatched.Error() + ": 0 of 1 fit"},
		{"part of address", "", "", "32 main", "", "", true, ""},
		{"other house number", "", "", "Alex 3 Main", "", "", true, ErrAddressUnmatched.Error() + ": 0 of 1 fit"},
		{"only filler", "", "", "sa balay", "", "", true, ErrAddressUnmatched.Error() + ": 0 of 1 fit"},
		{"several people", "", "", "main toronto", "", "", true, ErrAddressUnmatched.Error() + ": 2 of 2 fit"},
		{"one of several", "", "", "alex", "", "", true, ""},
		{"late address radio", "", "", "", "", "", true, ""},
		{"duplicate address", "", "", "", "", "", true, ""},
		{"address with a typo", "", "", "alex 32 torronto", "", "", true, ""},
		{"spaced postal code", "", "", "m1k 5j3", "", "", true, ""},
		{"joined postal code", "", "", "32 main M1K5J3", "", "", true, ""},
		{"late matching payment", "", "", "", "", delayedPayPage, true, ""},
		{"duplicate payment", "", "", "", "", duplicatePayPage, true, "failed cardChoose verification: 2 saved cards share the same last digits"},
		{"second payment", "Mastercard 1234", "Mastercard 1234 and gift balance", "", "", "", true, `failed cardVerify verification: review reads "Paying with Mastercard #### and gift balance"`},
		{"zero total", "$12.10", "$0.00", "", "", "", true, "failed preview verification"},
		{"regulatory fee row", orderTotalRow, `<div class="order-summary-line-term">Estimated Regulatory Fees:</div><div class="order-summary-line-definition">$0.50</div>` + orderTotalRow, "", "", "", true, ""},
		{"promotion summary row", orderTotalRow, `<div class="order-summary-line-term">Promotion applied::</div><div class="order-summary-line-definition">--</div>` + orderTotalRow, "", "", "", true, ""},
		{"near-miss promotion row", orderTotalRow, `<div class="order-summary-line-term">Promotion applied:</div><div class="order-summary-line-definition">--</div>` + orderTotalRow, "", "", "", true, "failed preview verification"},
		{"negative promotion row", orderTotalRow, `<div class="order-summary-line-term">Promotion applied::</div><div class="order-summary-line-definition">-$1.00</div>` + `<div class="order-summary-line-term">Order Total:</div><div class="order-summary-line-definition">$11.10</div>`, "", "", "", true, ""},
		{"positive promotion row", orderTotalRow, `<div class="order-summary-line-term">Promotion applied::</div><div class="order-summary-line-definition">$1.00</div>` + orderTotalRow, "", "", "", true, "failed preview verification"},
		{"negative regulatory fee row", orderTotalRow, `<div class="order-summary-line-term">Estimated Regulatory Fees:</div><div class="order-summary-line-definition">-$0.50</div>` + orderTotalRow, "", "", "", true, "failed preview verification"},
		{"negative items row", `<div class="order-summary-line-term">Items (3):</div><div class="order-summary-line-definition">$10.00</div>`, `<div class="order-summary-line-term">Items (3):</div><div class="order-summary-line-definition">-$1.00</div>`, "", "", "", true, "failed preview verification"},
		{"unknown summary row", orderTotalRow, `<div class="order-summary-line-term">Estimated Tariffs:</div><div class="order-summary-line-definition">$0.50</div>` + orderTotalRow, "", "", "", true, "failed preview verification"},
		{"near-miss summary row", orderTotalRow, `<div class="order-summary-line-term">Estimated Regulatory Fee:</div><div class="order-summary-line-definition">$0.50</div>` + orderTotalRow, "", "", "", true, "failed preview verification"},
		{"negative shipping row", `Free Shipping:</div><div class="order-summary-line-definition">$0.00`, `Free Shipping:</div><div class="order-summary-line-definition">-$2.00`, "", "", "", true, "failed preview verification"},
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
		{"amex shown short", "Mastercard 1234", "Amex 1234", "", "American Express •••• 1234", amexPayPage, true, ""},
		{"amex shown in full", "Mastercard 1234", "American Express 1234", "", "American Express •••• 1234", strings.Replace(amexPayPage, "Amex", "American Express", 1), true, ""},
		{"amex configured short", "Mastercard 1234", "American Express 1234", "", "Amex •••• 1234", amexPayPage, true, ""},
		{"amex wrong brand", "", "", "", "American Express •••• 1234", "", true, `failed cardChoose verification: saved card reads "MasterCard ending in ####"`},
		{"co-branded wrong brand", "", "", "", "Example Trust Bank Visa Card Co •••• 1234", "", true, `failed cardChoose verification: saved card reads "MasterCard ending in ####"`},
		{"co-branded wrong digits", "", "", "", "Example Trust Bank Mastercard Card Co •••• 9999", "", true, "waiting for cardChoose: context deadline exceeded"},
		{"late payment change", selectedCardMarkup, latePaymentChangeMarkup, "", "", "", true, ""},
		{"missing payment change button", "", "", "", "", missingPaymentChangePage, true, ""},
		{"matching card ignores change", selectedCardMarkup, unusedPaymentChangeMarkup, "", "", "", true, ""},
		{"late review panels", "", "", "", "", "", true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			b.limits.step = 3 * time.Second
			b.limits.cardChange = 500 * time.Millisecond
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
				case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy", "/change", "/move-back":
					cart.ServeHTTP(w, r)
				case "/dp/B000ABC123", "/dp/B000DEF456":
					asin := strings.TrimPrefix(r.URL.Path, "/dp/")
					page := strings.Replace(fixture, `name="ASIN" type="hidden" value="B000ABC123"`, `name="ASIN" type="hidden" value="`+asin+`"`, 1)
					io.WriteString(w, strings.Replace(page, "'/cart'", "'/cart?asin="+asin+"'", 1))
				case "/cart":
					asin := r.URL.Query().Get("asin")
					if asin == "" {
						asin = "B000ABC123"
					}
					cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
						return append(rows, cartFixtureRow{id: "ROWADDED" + asin, asin: asin, quantity: 1, selected: true})
					})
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
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			quote, err := b.Quote(ctx, Pair{address, card}, []Line{
				{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
				{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
			}, nil)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("preview for %s returned %v, want no error", tc.name, err)
			}
			if tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("preview for %s returned %v, want error %q", tc.name, err, tc.wantErr)
			}
			if err == nil && quote.Address != savedAddress {
				t.Fatalf("preview for %s used address %q, want %q", tc.name, quote.Address, savedAddress)
			}
		})
	}
}

func TestReviewReturnsTotalCents(t *testing.T) {
	t.Parallel()
	b := testBrowser(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		page := strings.Replace(reviewPage, "<fieldset", `<span class="item-title">Notebook</span><span class="item-price">$5.10</span><span class="item-seller">Shop</span><fieldset`, 1)
		io.WriteString(w, strings.Replace(page, orderTotalRow, `<div>Promotion applied::</div><div class="order-summary-line-definition">-$1.00</div>`+orderTotalRow, 1))
	}))
	defer server.Close()
	b.origin = server.URL
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/checkout/p/test/spc"})
	if err != nil {
		t.Fatal(err)
	}
	s := session{
		page:    p,
		browser: b,
		pair:    Pair{Address: savedAddress, Card: "Example MasterCard® •••• 1234"},
		lines: []Line{
			{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
			{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
		},
	}
	defer s.close()
	value, err := s.step("preview")
	if err != nil {
		t.Fatal(err)
	}
	var quote Quote
	if err := json.Unmarshal([]byte(value), &quote); err != nil {
		t.Fatalf("want preview to return a quote, got %q: %v", value, err)
	}
	if len(quote.Items) != 2 || quote.Items[0].ASIN != "B000ABC123" || quote.Items[0].Title != "Notebook" || quote.Items[0].Seller != "Shop" || quote.Items[0].PriceCents == nil || *quote.Items[0].PriceCents != 510 || quote.Items[1].Quantity != 2 || quote.Items[1].PriceCents != nil {
		t.Fatalf("unexpected review items %+v", quote.Items)
	}
	if len(quote.Breakdown) != 5 || quote.Breakdown[2].Label != "Import Fees Deposit" {
		t.Fatalf("unexpected breakdown %+v", quote.Breakdown)
	}
	for i, want := range []int{1000, 0, 10, -100, 1210} {
		if got := quote.Breakdown[i].AmountCents; got == nil || *got != want {
			t.Errorf("row %d should be %d cents", i, want)
		}
	}
	if quote.TotalCents != 1210 || len(quote.Shipments) != 2 {
		t.Fatalf("want quote total 1210 cents with one shipment per line, got %+v", quote)
	}
}

func TestQuoteWaitsForExplicitSettleInterval(t *testing.T) {
	t.Parallel()
	b := testBrowser(t)
	b.limits.step = 10 * time.Second
	b.limits.quoteSettle = 2500 * time.Millisecond
	cart := &cartServer{checkoutPath: "/checkout/p/test/spc"}
	var changedAt atomic.Int64
	page := deliveryScript(`setTimeout(function() { `+
		`const totals = document.querySelectorAll('.order-summary-line-definition'); `+
		`totals[totals.length - 1].textContent = '$12.20'; `+
		`const at = Date.now(); `+
		`fetch('/changed?at=' + at) }, 600)`,
		deliveryBlock(0, "B000ABC123", 1, deliveryGroup("ship-a",
			deliveryOption("ship-a", "Fastest", "Today", "FREE", true))),
		deliveryBlock(1, "B000DEF456", 2, deliveryGroup("ship-b",
			deliveryOption("ship-b", "Tuesday", "Jan 5", "FREE", true))))
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy", "/change", "/move-back":
			cart.ServeHTTP(w, r)
		case "/dp/B000ABC123", "/dp/B000DEF456":
			asin := strings.TrimPrefix(r.URL.Path, "/dp/")
			fixturePage := strings.Replace(fixture, `name="ASIN" type="hidden" value="B000ABC123"`, `name="ASIN" type="hidden" value="`+asin+`"`, 1)
			io.WriteString(w, strings.Replace(fixturePage, "'/cart'", "'/cart?asin="+asin+"'", 1))
		case "/cart":
			asin := r.URL.Query().Get("asin")
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				return append(rows, cartFixtureRow{id: "ROWADDED" + asin, asin: asin, quantity: 1, selected: true})
			})
			http.Redirect(w, r, cartPath, http.StatusSeeOther)
		case "/checkout/p/test/spc":
			io.WriteString(w, page)
		case "/changed":
			at, err := strconv.ParseInt(r.URL.Query().Get("at"), 10, 64)
			if err != nil {
				t.Errorf("want the change time as an integer, got %q", r.URL.Query().Get("at"))
			}
			changedAt.Store(at)
		case "/submitted":
			t.Error("preview submitted a purchase")
		}
	}))
	defer server.Close()
	b.origin = server.URL
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	quote, err := b.Quote(ctx, Pair{savedAddress, "Example MasterCard® •••• 1234"}, []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
	}, nil)
	returnedAt := time.Now().UnixMilli()
	if err != nil {
		t.Fatalf("preview returned %v, want no error", err)
	}
	if quote.TotalCents != 1220 {
		t.Fatalf("want the total 1220 cents after the late change, got %d", quote.TotalCents)
	}
	if changedAt.Load() == 0 {
		t.Fatal("want the late total change to reach the test server before the quote returned, got no change time")
	}
	if waited := returnedAt - changedAt.Load(); waited < b.limits.quoteSettle.Milliseconds() {
		t.Fatalf("want the quote to wait the explicit 2500ms settle after the total changed, returned %dms after the change", waited)
	}
}

func nonCanadianPage(shipping string) string {
	summary := `<div id="subtotals-marketplace-table">`
	if shipping != "" {
		summary += `<div class="order-summary-line-term">Shipping & Handling:</div><div class="order-summary-line-definition">` + shipping + `</div>`
	}
	summary += `<table><tr class="grand-total-price"><td>Total</td><td>CDN$ 12.10</td></tr></table></div>`
	return `<!doctype html><html lang="en-us"><body>` +
		`<div id="shipaddress"><div class="displayAddressUL">Alex 32 Main</div></div>` +
		`<div id="payment-information"><div class="payment-method">Visa 1234</div></div>` +
		`<div id="spc-orders"><div data-asin="B000ABC123"><span class="quantity">1</span></div></div>` +
		summary +
		`<form action="/submitted" method="post" id="submitOrderButtonId"><input type="submit" name="placeYourOrder1"></form>` +
		`</body></html>`
}

func TestNonCanadianCheckoutShippingCents(t *testing.T) {
	t.Parallel()
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}
	for _, tc := range []struct {
		name     string
		shipping string
		want     int
	}{
		{"shipping row reports its charge", "$6.99", 699},
		{"missing shipping row reports zero", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			b.limits.step = 3 * time.Second
			b.limits.quoteSettle = 100 * time.Millisecond
			cart := &cartServer{checkoutPath: "/checkout"}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				switch r.URL.Path {
				case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy", "/change", "/move-back":
					cart.ServeHTTP(w, r)
				case "/dp/B000ABC123":
					io.WriteString(w, strings.Replace(fixture, "'/cart'", "'/cart?asin=B000ABC123'", 1))
				case "/cart":
					asin := r.URL.Query().Get("asin")
					if asin == "" {
						asin = "B000ABC123"
					}
					cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
						return append(rows, cartFixtureRow{id: "ROWADDED" + asin, asin: asin, quantity: 1, selected: true})
					})
					http.Redirect(w, r, cartPath, http.StatusSeeOther)
				case "/checkout":
					io.WriteString(w, nonCanadianPage(tc.shipping))
				case "/submitted":
					t.Error("preview submitted a purchase")
				}
			}))
			defer server.Close()
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			quote, err := b.Quote(ctx, Pair{"Alex 32 Main", "Visa 1234"}, lines, nil)
			if err != nil {
				t.Fatalf("preview returned %v, want no error", err)
			}
			if quote.TotalCents != 1210 || quote.ShippingCents != tc.want {
				t.Fatalf("want total 1210 and shipping %d cents, got %d and %d", tc.want, quote.TotalCents, quote.ShippingCents)
			}
		})
	}
}

func TestChangedReviewCannotSubmit(t *testing.T) {
	b := testBrowser(t)
	var attempts atomic.Int32
	useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/submitted" {
			attempts.Add(1)
			return
		}
		io.WriteString(w, reviewPage)
	}))
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + "/checkout/p/test/spc"})
	if err != nil {
		t.Fatal(err)
	}
	s := session{browser: b, page: p, lines: twoLines(), pair: Pair{savedAddress, "Example MasterCard® •••• 1234"}}
	defer s.close()
	review, err := s.readReview()
	if err != nil {
		t.Fatal(err)
	}
	confirmed := review.quote
	approved, err := review.approve(s.lines, nil, &confirmed)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Eval(`()=>{document.querySelector('#subtotals-marketplace-table .order-summary-line-definition').innerText='$9.50'}`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.submit(approved); !errors.Is(err, errNotSubmitted) || !errors.Is(err, errVerification) {
		t.Fatalf("changed breakdown accepted: %v", err)
	}
	if attempts.Load() != 0 {
		t.Fatal("unexpected submit after review changed")
	}
}
