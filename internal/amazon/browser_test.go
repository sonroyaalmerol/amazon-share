package amazon

import (
	"context"
	"errors"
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

const (
	cartFilled = `<!doctype html><span id="nav-cart-count">1</span><div id="sc-active-cart">` +
		`<div class="sc-list-item" data-asin="B000ABC123" data-quantity="1">` +
		`<form method="post" action="/delete"><input type="submit" name="submit.delete.0" value="Delete"></form>` +
		`<form method="post" action="/save"><input type="submit" name="submit.save.0" value="Save for later"></form>` +
		`</div></div><div id="sc-saved-cart"><div class="sc-list-item" data-asin="B000ABC123">Saved</div></div>`
	cartPending = `<!doctype html><span id="nav-cart-count">1</span><div id="sc-active-cart">` +
		`<div class="sc-list-item" data-asin="B000ABC123" data-quantity="1">` +
		`<form onsubmit="event.preventDefault();var r=this.parentElement;var x=new XMLHttpRequest();x.open('POST','/delete',false);x.send();this.remove();var s=document.createElement('span');s.textContent='was removed';r.append(s);var i=document.createElement('input');i.type='submit';i.name='submit.delete.0';i.value='Delete';i.style.display='none';r.append(i)">` +
		`<input type="submit" name="submit.delete.0" value="Delete"></form></div></div>` +
		`<div id="sc-saved-cart"><div class="sc-list-item" data-asin="B000ABC123">Saved</div></div>`
	cartEmpty = `<!doctype html><span id="nav-cart-count">0</span><div id="sc-active-cart">` +
		`<h1 class="sc-empty-cart-header">Empty</h1>` +
		`<div class="sc-list-item" data-asin="B000ABC123" style="display:none"></div></div>` +
		`<div id="sc-saved-cart"><div class="sc-list-item" data-asin="B000ABC123">Saved</div></div>`
	cartRemoved = `<!doctype html><span id="nav-cart-count">0</span><div id="sc-active-cart">` +
		`<h1 class="sc-empty-cart-header">Empty</h1>` +
		`<div class="sc-list-item" data-asin="B000ABC123">was removed` +
		`<input type="submit" name="submit.delete.0" value="Delete" style="display:none"></div></div>`
	customProduct = `<!doctype html><span id="nav-cart-count">0</span>` +
		`<input id="ASIN" type="hidden" value="B000ABC123">` +
		`<button id="gestalt-popover-button-announce" onclick="document.getElementById('gc-iframe').src='/customization/form'">Customize now</button>` +
		`<iframe id="gc-iframe" width="400" height="400"></iframe>`
	customForm = `<!doctype html><div class="gc-component gc-TextInputComponent">` +
		`<span class="gc-component-label">Message</span><input type="text" maxlength="20">` +
		`<button role="combobox">Quantity: 1</button>` +
		`<button data-testid="gc-add-to-cart-button" onclick="var x=new XMLHttpRequest();x.open('POST','/add',false);x.send();document.querySelector=()=>{throw Error('added')}">Add to cart</button>` +
		`</div>`
)

type cartSite struct {
	added, deleted, occupied atomic.Bool
	deletes, saves, reloads  atomic.Int32
	submits                  atomic.Int32
	cancel                   func()
	brokenDelete             bool
	removedRow               bool
	racyDelete               bool
	staleDelete              bool
	customize                bool
	badAddress               bool
	badConfirmation          bool
}

func (c *cartSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	page := fixture
	if c.badAddress {
		page = strings.Replace(page, `Alex  32 Main`, `Alex  32 Main Unit 2`, 1)
	}
	switch r.URL.Path {
	case "/gp/cart/view.html":
		if c.deleted.Load() {
			c.reloads.Add(1)
		}
		if c.occupied.Load() || c.added.Load() && !c.deleted.Load() {
			if c.removedRow {
				io.WriteString(w, cartPending)
				return
			}
			io.WriteString(w, cartFilled)
			return
		}
		if c.deleted.Load() && c.removedRow {
			io.WriteString(w, cartRemoved)
			return
		}
		io.WriteString(w, cartEmpty)
	case "/dp/B000ABC123":
		if c.customize {
			io.WriteString(w, customProduct)
			return
		}
		product, _, _ := strings.Cut(page, `<input type="button" name="proceedToRetailCheckout"`)
		io.WriteString(w, product)
	case "/customization/form":
		io.WriteString(w, customForm)
	case "/add":
		c.added.Store(true)
	case "/cart":
		c.added.Store(true)
		io.WriteString(w, `<span id="nav-cart-count">1</span><input type="button" name="proceedToRetailCheckout" onclick="location.href='/checkout'">`)
	case "/checkout":
		if c.cancel != nil {
			c.cancel()
		}
		io.WriteString(w, page)
	case "/delete":
		c.deletes.Add(1)
		if c.racyDelete || c.brokenDelete {
			if c.racyDelete {
				c.deleted.Store(true)
			}
			io.WriteString(w, strings.Replace(cartFilled, `</div></div>`,
				`</div><div class="sc-list-item" data-asin="B000ABC123"><input type="submit" name="submit.delete.1" value="Delete"></div></div>`, 1))
			return
		}
		if c.staleDelete {
			c.deleted.Store(true)
			io.WriteString(w, `<!doctype html><span id="nav-cart-count">2</span><div id="sc-active-cart"></div>`)
			return
		}
		c.deleted.Store(true)
		io.WriteString(w, cartRemoved)
	case "/save":
		c.saves.Add(1)
		io.WriteString(w, cartEmpty)
	case "/submitted":
		c.submits.Add(1)
		if c.badConfirmation {
			io.WriteString(w, `<div id="order-number">Order # 123</div>`)
			return
		}
		io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
	default:
		io.WriteString(w, page)
	}
}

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
		if !errors.Is(err, errCartOccupied) {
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
	t.Run("preview removes its item and keeps saved for later", func(t *testing.T) {
		site := &cartSite{}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); err != nil {
			t.Fatal(err)
		}
		if site.deletes.Load() != 1 || site.saves.Load() != 0 || !site.deleted.Load() {
			t.Fatalf("want one delete, no save, and a deleted cart; got deletes %d saves %d deleted %v", site.deletes.Load(), site.saves.Load(), site.deleted.Load())
		}
	})
	t.Run("failed checkout step removes its item", func(t *testing.T) {
		site := &cartSite{badAddress: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210)
		if !errors.Is(err, errVerification) || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want errVerification without errCartNotCleared, got %v", err)
		}
		if site.deletes.Load() != 1 || !site.deleted.Load() {
			t.Fatalf("want one delete so the failed checkout leaves the cart empty; got deletes %d deleted %v", site.deletes.Load(), site.deleted.Load())
		}
	})
	t.Run("cancelled caller context still clears cart", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		site := &cartSite{cancel: cancel}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210)
		if err == nil || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want a cancelled preview failure without errCartNotCleared, got %v", err)
		}
		if site.deletes.Load() != 1 || !site.deleted.Load() {
			t.Fatalf("want one delete so the cancelled preview leaves the cart empty; got deletes %d deleted %v", site.deletes.Load(), site.deleted.Load())
		}
	})
	t.Run("initially occupied cart is left untouched", func(t *testing.T) {
		site := &cartSite{}
		site.occupied.Store(true)
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); !errors.Is(err, errCartOccupied) {
			t.Fatalf("want errCartOccupied on an occupied cart, got %v", err)
		}
		if site.deletes.Load() != 0 || site.saves.Load() != 0 {
			t.Fatalf("want no delete or save on an occupied cart; got deletes %d saves %d", site.deletes.Load(), site.saves.Load())
		}
	})
	t.Run("submit attempt skips cleanup", func(t *testing.T) {
		site := &cartSite{badConfirmation: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if _, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); err == nil {
			t.Fatal("expected confirmation failure")
		}
		if site.submits.Load() != 1 {
			t.Fatalf("want exactly one submit attempt, got %d", site.submits.Load())
		}
		if site.deletes.Load() != 0 || site.deleted.Load() {
			t.Fatalf("want no delete after a submit attempt; got deletes %d deleted %v", site.deletes.Load(), site.deleted.Load())
		}
	})
	t.Run("deleted row with hidden delete input still clears", func(t *testing.T) {
		site := &cartSite{removedRow: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); err != nil {
			t.Fatal(err)
		}
		if site.deletes.Load() != 1 || site.reloads.Load() != 1 || site.saves.Load() != 0 || !site.deleted.Load() {
			t.Fatalf("want one delete with one reload and no save; got deletes %d reloads %d saves %d deleted %v", site.deletes.Load(), site.reloads.Load(), site.saves.Load(), site.deleted.Load())
		}
	})
	t.Run("delete navigation race still clears", func(t *testing.T) {
		site := &cartSite{racyDelete: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); err != nil {
			t.Fatal(err)
		}
		if site.deletes.Load() != 1 || !site.deleted.Load() {
			t.Fatalf("want one delete that empties the cart despite the navigation race; got deletes %d deleted %v", site.deletes.Load(), site.deleted.Load())
		}
	})
	t.Run("stale cart after delete reloads to empty", func(t *testing.T) {
		site := &cartSite{staleDelete: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210); err != nil {
			t.Fatal(err)
		}
		if site.deletes.Load() != 1 || !site.deleted.Load() {
			t.Fatalf("want one delete that empties the stale cart; got deletes %d deleted %v", site.deletes.Load(), site.deleted.Load())
		}
	})
	t.Run("cleanup failure is reported", func(t *testing.T) {
		site := &cartSite{brokenDelete: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210)
		if !errors.Is(err, errCartNotCleared) || site.deletes.Load() != 1 {
			t.Fatalf("want errCartNotCleared after one delete, got deletes %d error %v", site.deletes.Load(), err)
		}
	})
	t.Run("checkout and cleanup failures are both kept", func(t *testing.T) {
		site := &cartSite{badAddress: true, brokenDelete: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}, 1210)
		if !errors.Is(err, errVerification) || !errors.Is(err, errCartNotCleared) || site.deletes.Load() != 1 {
			t.Fatalf("want errVerification and errCartNotCleared after one delete, got deletes %d error %v", site.deletes.Load(), err)
		}
	})
	t.Run("configure failure after add still clears", func(t *testing.T) {
		site := &cartSite{customize: true}
		server := httptest.NewServer(site)
		defer server.Close()
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123", Customization: map[string]string{"Message": "Sample"}, AcceptTerms: true}, 1210)
		if !errors.Is(err, errConfigureVerification) || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want errConfigureVerification without errCartNotCleared, got %v", err)
		}
		if site.deletes.Load() != 1 || !site.deleted.Load() {
			t.Fatalf("want one delete so the configure failure leaves the cart empty; got deletes %d deleted %v", site.deletes.Load(), site.deleted.Load())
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
			if status, err = b.Status(ctx, Pair{Card: pair.Card}, id); err != nil || status != "out_for_delivery" {
				t.Fatalf("card-only status returned %q, %v", status, err)
			}
			if status, err = b.Status(ctx, Pair{"Alex, 32 Main", pair.Card}, id); err != nil || status != "out_for_delivery" {
				t.Fatalf("comma address status returned %q, %v", status, err)
			}
			if _, err = b.Status(ctx, Pair{"Alex 32 Main Unit 2", pair.Card}, id); err == nil {
				t.Fatal("accepted other address")
			}
			if _, err = b.Status(ctx, Pair{Card: "Visa 5678"}, id); err == nil {
				t.Fatal("leaked card-only status")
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
