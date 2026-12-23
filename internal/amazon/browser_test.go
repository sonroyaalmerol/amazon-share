package amazon

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const fixture = `<!doctype html>
<span id="nav-cart-count">0</span>
<div id="sc-active-cart"><h1 class="sc-empty-cart-header">Empty</h1></div>
<form><input name="ASIN" type="hidden" value="B000ABC123">
<button id="add-to-cart-button" type="button" onclick="location.href='/cart'">Add</button></form>
<input type="button" name="proceedToRetailCheckout" onclick="location.href='/checkout'">
<div id="shipaddress"><div class="displayAddressUL">Other Address</div></div>
<button id="addressChangeLinkId" onclick="addresses.hidden=false">Change</button>
<div id="addresses" hidden>
<div class="address-book-entry"><span class="displayAddressUL">Alex  32 Main</span><input id="addr" type="radio"></div>
<input name="shipToThisAddress" type="button" onclick="if(addr.checked)document.querySelector('#shipaddress div').innerText='Alex 32 Main'"></div>
<div id="payment-information"><div class="payment-method">Other Card</div></div>
<button id="paymentChangeLinkId" onclick="cards.hidden=false">Change</button>
<div id="cards" hidden>
<div class="pmts-payment-instrument"><span class="pmts-instrument-display-name">Visa 1234</span><input id="visa" type="radio"></div>
<input name="ppw-widgetEvent:SetPaymentPlanSelectContinueEvent" type="button" onclick="if(visa.checked)document.querySelector('.payment-method').innerText='Visa 1234'"></div>
<div id="spc-orders"><div data-asin="B000ABC123"><span class="quantity">1</span></div></div>
<table id="subtotals-marketplace-table"><tr class="grand-total-price"><td>Total</td><td>CDN$ 12.10</td></tr></table>
<div id="submitOrderButtonId"><input type="button" name="placeYourOrder1" onclick="location.href='/submitted'"></div>
<div data-component="orderId"><span>123-1234567-7654321</span></div>
<div data-component="shippingAddress"><ul class="a-unordered-list"><li>Alex 32 Main</li></ul></div>
<div data-component="viewPaymentPlanSummaryWidget"><div class="a-section">Visa 1234</div></div>
<div data-component="shipmentStatus"><h4 class="od-status-message">Out for delivery today</h4><div class="od-status-message"></div></div>`

func TestRejectOtherBrowser(t *testing.T) {
	path, err := exec.LookPath("true")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := hexiumBinary(path); err == nil {
		t.Fatal("accepted a non-Hexium binary")
	}
}

func TestSavedProfile(t *testing.T) {
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/gp/cart/view.html":
			io.WriteString(w, fixture)
		case "/gp/your-account/order-history":
			if _, err := r.Cookie("fixture"); err != nil {
				http.SetCookie(w, &http.Cookie{Name: "fixture", Value: "present", MaxAge: 3600, Path: "/", HttpOnly: true})
				io.WriteString(w, `<input id="ap_email">`)
				return
			}
			io.WriteString(w, `<a id="nav-item-signout">Sign out</a>`)
		}
	}))
	defer server.Close()
	cfg := Config{Profile: t.TempDir()}
	for attempt := range 2 {
		b, err := Open(cfg, false)
		if err != nil {
			t.Fatal(err)
		}
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		err = b.Check(ctx)
		cancel()
		b.Close()
		if attempt == 0 && (err == nil || !strings.Contains(err.Error(), "sign in using")) {
			t.Fatalf("expected sign-in, got %v", err)
		}
		if attempt == 1 && err != nil {
			t.Fatalf("profile did not persist: %v", err)
		}
	}
}

func TestHexium(t *testing.T) {
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	b, err := Open(Config{Profile: t.TempDir()}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	t.Run("signed in with occupied cart", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			switch r.URL.Path {
			case "/gp/cart/view.html":
				io.WriteString(w, strings.Replace(fixture, `id="nav-cart-count">0`, `id="nav-cart-count">1`, 1))
			case "/gp/your-account/order-history":
				io.WriteString(w, `<a id="nav-item-signout">Sign out</a>`)
			}
		}))
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		err := b.Check(ctx)
		if err == nil || !strings.Contains(err.Error(), "shared cart contains items") {
			t.Fatalf("expected occupied cart, got %v", err)
		}
	})
	pair := Pair{"Alex 32 Main", "Visa 1234"}
	const id = "123-1234567-7654321"
	t.Run("offers page before checkout", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			switch r.URL.Path {
			case "/cart":
				io.WriteString(w, `<span id="nav-cart-count">1</span><input type="button" name="proceedToRetailCheckout" onclick="location.href='/checkout/byg/'">`)
			case "/checkout/byg/":
				io.WriteString(w, strings.Repeat(`<a name="checkout-byg-ptc-button" href="/checkout">Continue to checkout</a>`, 2))
			case "/dp/B000ABC123":
				product, _, _ := strings.Cut(fixture, `<input type="button" name="proceedToRetailCheckout"`)
				io.WriteString(w, product)
			default:
				io.WriteString(w, fixture)
			}
		}))
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); err != nil {
			t.Fatal(err)
		}
	})
	for _, tc := range []struct {
		name, old, replacement string
		limit                  int
		want                   bool
	}{
		{"exact cost", "", "", 1210, true},
		{"too much", "", "", 1209, false},
		{"other asin", `data-asin="B000ABC123"`, `data-asin="B000ABC124"`, 1210, false},
		{"two items", `class="quantity">1`, `class="quantity">2`, 1210, false},
		{"credit", "Total", "Gift card", 1210, false},
		{"split payment", `id="payment-information">`, `id="payment-information">Mastercard ending in 8721`, 1210, false},
		{"applied balance", `id="payment-information">`, `id="payment-information">Gift card applied`, 1210, false},
		{"recurring", `data-asin="B000ABC123">`, `data-asin="B000ABC123">Subscribe &amp; Save`, 1210, false},
		{"foreign", "CDN$", "US$", 1210, false},
		{"ambiguous currency", "CDN$", "$", 1210, false},
		{"separate currency", "Total</td><td>CDN$", `Total <span class="payment-currency">CAD</span></td><td>$`, 1210, true},
		{"other card", "Visa 1234", "Visa 1235", 1210, false},
		{"other address", "Alex  32 Main", "Alex  32 Main Unit 2", 1210, false},
		{"nonempty", `id="nav-cart-count">0`, `id="nav-cart-count">1`, 1210, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := strings.Replace(fixture, tc.old, tc.replacement, 1)
			var submitted atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "text/html")
				switch r.URL.Path {
				case "/gp/your-account/order-details":
					if r.URL.Query().Get("orderID") == "123-1234567-7654324" {
						io.WriteString(w, strings.ReplaceAll(html, id, "123-1234567-7654324")+`<div data-component="shipmentStatus"><h4 class="od-status-message">Delivered</h4></div>`)
						return
					}
					if r.URL.Query().Get("orderID") == "123-1234567-7654323" {
						html := strings.ReplaceAll(html, id, "123-1234567-7654323")
						io.WriteString(w, strings.ReplaceAll(html, "Out for delivery today", "Arriving tomorrow")+`<div data-component="shipmentStatus"><h4 class="od-status-message">Arriving Friday</h4></div>`)
						return
					}
					io.WriteString(w, html)
				case "/submitted":
					submitted.Add(1)
					io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
				case "/cart":
					io.WriteString(w, `<span id="nav-cart-count">1</span><input type="button" name="proceedToRetailCheckout" onclick="location.href='/checkout'">`)
				case "/dp/B000ABC123":
					product, _, _ := strings.Cut(html, `<input type="button" name="proceedToRetailCheckout"`)
					io.WriteString(w, product)
				default:
					io.WriteString(w, html)
				}
			}))
			defer server.Close()
			b.origin = server.URL
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, tc.limit); (err == nil) != tc.want || submitted.Load() != 0 {
				t.Fatalf("preview submitted %d, error %v", submitted.Load(), err)
			}
			got, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"}, tc.limit)
			if !tc.want {
				if err == nil || got != "" || ctx.Err() != nil || submitted.Load() != 0 {
					t.Fatalf("expected rejection, got %q, %v", got, err)
				}
				return
			}
			if err != nil || got != id || submitted.Load() != 1 {
				t.Fatalf("got %q, %v", got, err)
			}
			status, err := b.Status(ctx, pair, id)
			if err != nil || status != "out_for_delivery" {
				t.Fatalf("got %q, %v", status, err)
			}
			if _, err = b.Status(ctx, Pair{pair.Address, "Visa 5678"}, id); err == nil {
				t.Fatal("leaked status")
			}
			if _, err = b.Status(ctx, pair, "123-1234567-7654322"); err == nil {
				t.Fatal("wrong order")
			}
			if status, err = b.Status(ctx, pair, "123-1234567-7654323"); err != nil || status != "arriving" {
				t.Fatalf("expected arriving for two shipments, got %q %v", status, err)
			}
			if _, err = b.Status(ctx, pair, "123-1234567-7654324"); err == nil {
				t.Fatal("mixed shipment states accepted")
			}
		})
	}
}
