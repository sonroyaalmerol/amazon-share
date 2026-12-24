package amazon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const fixture = `<!doctype html>
<span id="nav-cart-count">0</span>
<div id="sc-active-cart" data-cart-total-item-count="0"><h1 class="sc-empty-cart-header">Empty</h1></div>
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

const rowAdded = "ROWADDED00000000000000000000000005"

type cartSite struct {
	cart            *cartServer
	page            string
	submits         atomic.Int32
	mu              sync.Mutex
	bought          []string
	badAddress      bool
	badConfirmation bool
	customize       bool
	cancel          func()
	onCheckout      func(cart *cartServer)
	onSubmit        func(cart *cartServer)
}

func newCartSite(rows ...cartFixtureRow) *cartSite {
	return &cartSite{cart: &cartServer{checkoutPath: "/checkout", rows: rows}, page: fixture}
}

func addOrderLine(cart *cartServer) {
	cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
		return append(rows, cartFixtureRow{id: rowAdded, asin: "B000ABC123", quantity: 1, selected: true})
	})
}

func (c *cartSite) checkoutPage() string {
	page := c.page
	if c.badAddress {
		page = strings.Replace(page, `Alex  32 Main`, `Alex  32 Main Unit 2`, 1)
	}
	var items strings.Builder
	for _, row := range c.cart.tickedRows() {
		fmt.Fprintf(&items, `<div data-asin="%s"><span class="quantity">%d</span></div>`, row.asin, row.quantity)
	}
	return strings.Replace(page, `<div id="spc-orders"><div data-asin="B000ABC123"><span class="quantity">1</span></div></div>`,
		`<div id="spc-orders">`+items.String()+`</div>`, 1)
}

func (c *cartSite) recordPurchase() {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, row := range c.cart.tickedRows() {
		c.bought = append(c.bought, row.id)
	}
}

func (c *cartSite) boughtRows() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.bought...)
}

func (c *cartSite) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	switch r.URL.Path {
	case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy":
		c.cart.ServeHTTP(w, r)
	case "/dp/B000ABC123":
		if c.customize {
			io.WriteString(w, customProduct)
			return
		}
		product, _, _ := strings.Cut(c.page, `<input type="button" name="proceedToRetailCheckout"`)
		io.WriteString(w, product)
	case "/customization/form":
		io.WriteString(w, customForm)
	case "/add":
		addOrderLine(c.cart)
	case "/cart":
		addOrderLine(c.cart)
		http.Redirect(w, r, cartPath, http.StatusSeeOther)
	case "/checkout/byg/":
		io.WriteString(w, strings.Repeat(`<a name="checkout-byg-ptc-button" href="/checkout">Continue to checkout</a>`, 2))
	case "/checkout":
		if c.cancel != nil {
			c.cancel()
		}
		if c.onCheckout != nil {
			c.onCheckout(c.cart)
		}
		io.WriteString(w, c.checkoutPage())
	case "/submitted":
		c.submits.Add(1)
		c.recordPurchase()
		if c.onSubmit != nil {
			c.onSubmit(c.cart)
		}
		if c.badConfirmation {
			io.WriteString(w, `<div id="order-number">Order # 123</div>`)
			return
		}
		io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
	default:
		http.NotFound(w, r)
	}
}

func useOrigin(t *testing.T, b *Browser, handler http.Handler) {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	b.origin = server.URL
}

func requireTickState(t *testing.T, cart *cartServer, id string, ticked bool) {
	t.Helper()
	row, ok := cart.rowState(id)
	if !ok || row.selected != ticked {
		t.Fatalf("want row %s present with ticked %v, got %+v present %v", id, ticked, row, ok)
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
	cfg := Config{Profile: t.TempDir(), disableComponentUpdate: true}
	for attempt := range 2 {
		b, err := Open(cfg, false)
		if err != nil {
			t.Fatal(err)
		}
		b.origin = server.URL
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		_, err = b.Check(ctx)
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

func TestProfileLock(t *testing.T) {
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	cfg := Config{Profile: t.TempDir(), disableComponentUpdate: true}
	first, err := Open(cfg, false)
	if err != nil {
		t.Fatal(err)
	}
	dup, err := Open(cfg, false)
	if dup != nil {
		dup.Close()
	}
	if !errors.Is(err, errProfileLocked) {
		first.Close()
		t.Fatalf("want errProfileLocked from a second Open on the same profile, got %v", err)
	}
	first.Close()
	second, err := Open(cfg, false)
	if err != nil {
		t.Fatalf("want Open to succeed after Close released the profile lock, got %v", err)
	}
	second.Close()
}

func TestHexium(t *testing.T) {
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	b, err := Open(Config{Profile: t.TempDir(), disableComponentUpdate: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	t.Run("signed in with items in cart counts them", func(t *testing.T) {
		cart := &cartServer{rows: []cartFixtureRow{
			{id: rowTicked, asin: "B000OTHER01", quantity: 2, selected: true},
			{id: rowUnticked, asin: "B000OTHER02", quantity: 3, selected: false},
		}}
		useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			switch r.URL.Path {
			case "/gp/cart/view.html":
				cart.ServeHTTP(w, r)
			case "/gp/your-account/order-history":
				io.WriteString(w, `<a id="nav-item-signout">Sign out</a>`)
			}
		}))
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		count, err := b.Check(ctx)
		if err != nil || count != 5 {
			t.Fatalf("want five units across the active cart rows for a signed-in session, got %d, %v", count, err)
		}
	})
	pair := Pair{"Alex 32 Main", "Visa 1234"}
	const id = "123-1234567-7654321"
	t.Run("offers page before checkout", func(t *testing.T) {
		site := newCartSite()
		site.cart.checkoutPath = "/checkout/byg/"
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("preview restores other ticks and removes its item", func(t *testing.T) {
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}); err != nil {
			t.Fatal(err)
		}
		if site.cart.deletes.Load() != 1 || site.cart.saves.Load() != 0 {
			t.Fatalf("want one delete of its own row and no save; got deletes %d saves %d", site.cart.deletes.Load(), site.cart.saves.Load())
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want its own row removed after preview")
		}
		requireTickState(t, site.cart, rowTicked, true)
		requireTickState(t, site.cart, rowUnticked, false)
	})
	t.Run("purchase buys only its line and restores other ticks", func(t *testing.T) {
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		got, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"})
		if err != nil || got != id {
			t.Fatalf("want order %s, got %q, %v", id, got, err)
		}
		if !slices.Equal(site.boughtRows(), []string{rowAdded}) {
			t.Fatalf("want only its own row bought, got %v", site.boughtRows())
		}
		if site.cart.deletes.Load() != 0 {
			t.Fatalf("want no delete after a purchase, got %d", site.cart.deletes.Load())
		}
		requireTickState(t, site.cart, rowTicked, true)
		requireTickState(t, site.cart, rowUnticked, false)
	})
	t.Run("failed checkout restores other ticks and removes its item", func(t *testing.T) {
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		)
		site.badAddress = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"})
		if !errors.Is(err, errVerification) || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want errVerification without errCartNotCleared, got %v", err)
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want its own row removed after a failed checkout")
		}
		requireTickState(t, site.cart, rowTicked, true)
		requireTickState(t, site.cart, rowUnticked, false)
	})
	t.Run("cancelled caller context still clears cart", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		site := newCartSite()
		site.cancel = cancel
		useOrigin(t, b, site)
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"})
		if err == nil || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want a cancelled preview failure without errCartNotCleared, got %v", err)
		}
		if site.cart.deletes.Load() != 1 {
			t.Fatalf("want one delete so the cancelled preview leaves the cart empty; got deletes %d", site.cart.deletes.Load())
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want its own row removed after a cancelled preview")
		}
	})
	t.Run("same-ASIN row is saved and not moved back", func(t *testing.T) {
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}); err != nil {
			t.Fatal(err)
		}
		if site.cart.saves.Load() != 1 || !slices.Equal(site.cart.savedASINs(), []string{"B000ABC123"}) {
			t.Fatalf("want the same-ASIN row saved once, got %d saves for %v", site.cart.saves.Load(), site.cart.savedASINs())
		}
		if _, ok := site.cart.rowState(rowOursTwo); ok {
			t.Fatal("want the saved same-ASIN row kept out of the active cart after restore")
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("row added mid-checkout prevents submit", func(t *testing.T) {
		site := newCartSite()
		site.onCheckout = func(cart *cartServer) {
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				return append(rows, cartFixtureRow{id: "ROWLATE000000000000000000000000006", asin: "B000OTHER03", quantity: 1, selected: true})
			})
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"})
		if !errors.Is(err, errVerification) {
			t.Fatalf("want errVerification when a second item is ticked on review, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit, got %d", site.submits.Load())
		}
		requireTickState(t, site.cart, "ROWLATE000000000000000000000000006", true)
	})
	t.Run("quantity change mid-checkout prevents submit", func(t *testing.T) {
		site := newCartSite()
		site.onCheckout = func(cart *cartServer) {
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				for index := range rows {
					rows[index].quantity = 2
				}
				return rows
			})
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"})
		if !errors.Is(err, errVerification) {
			t.Fatalf("want errVerification when the line has two units on review, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit, got %d", site.submits.Load())
		}
	})
	t.Run("submit attempt skips cleanup", func(t *testing.T) {
		site := newCartSite()
		site.badConfirmation = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if _, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"}); err == nil {
			t.Fatal("expected confirmation failure")
		}
		if site.submits.Load() != 1 {
			t.Fatalf("want exactly one submit attempt, got %d", site.submits.Load())
		}
		if site.cart.deletes.Load() != 0 {
			t.Fatalf("want no delete after a submit attempt; got deletes %d", site.cart.deletes.Load())
		}
		if _, ok := site.cart.rowState(rowAdded); !ok {
			t.Fatal("want its own row left in the cart after a submit attempt")
		}
	})
	t.Run("cleanup failure is reported", func(t *testing.T) {
		site := newCartSite()
		site.cart.brokenDelete = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"})
		if !errors.Is(err, errCartNotCleared) || site.cart.deletes.Load() != 1 {
			t.Fatalf("want errCartNotCleared after one delete, got deletes %d error %v", site.cart.deletes.Load(), err)
		}
	})
	t.Run("checkout and cleanup failures are both kept", func(t *testing.T) {
		site := newCartSite()
		site.badAddress = true
		site.cart.brokenDelete = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"})
		if !errors.Is(err, errVerification) || !errors.Is(err, errCartNotCleared) || !strings.Contains(err.Error(), "failed addressChoose") || site.cart.deletes.Load() != 1 {
			t.Fatalf("want failed addressChoose, errVerification and errCartNotCleared after one delete, got deletes %d error %v", site.cart.deletes.Load(), err)
		}
	})
	t.Run("configure failure after add still clears", func(t *testing.T) {
		site := newCartSite()
		site.customize = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123", Customization: map[string]string{"Message": "Sample"}, AcceptTerms: true})
		if !errors.Is(err, errConfigureVerification) || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want errConfigureVerification without errCartNotCleared, got %v", err)
		}
		if site.cart.deletes.Load() != 1 {
			t.Fatalf("want one delete so the configure failure leaves the cart empty; got deletes %d", site.cart.deletes.Load())
		}
	})
	t.Run("restore failure after purchase still returns the order id", func(t *testing.T) {
		site := newCartSite(cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true})
		site.onSubmit = func(cart *cartServer) {
			cart.rejectTick(rowTicked)
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		got, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"})
		if err != nil || got != id {
			t.Fatalf("want order %s despite the failed restore, got %q, %v", id, got, err)
		}
		requireTickState(t, site.cart, rowTicked, false)
	})
	for _, tc := range []struct {
		name, old, replacement string
		want                   bool
	}{
		{"exact order", "", "", true},
		{"other asin", `data-asin="B000ABC123"`, `data-asin="B000ABC124"`, false},
		{"two items", `class="quantity">1`, `class="quantity">2`, false},
		{"credit", "Total", "Gift card", false},
		{"split payment", `id="payment-information">`, `id="payment-information">Mastercard ending in 8721`, false},
		{"applied balance", `id="payment-information">`, `id="payment-information">Gift card applied`, false},
		{"recurring", `data-asin="B000ABC123">`, `data-asin="B000ABC123">Subscribe &amp; Save`, false},
		{"foreign", "CDN$", "US$", false},
		{"ambiguous currency", "CDN$", "$", false},
		{"separate currency", "Total</td><td>CDN$", `Total <span class="payment-currency">CAD</span></td><td>$`, true},
		{"other card", "Visa 1234", "Visa 1235", false},
		{"other address", "Alex  32 Main", "Alex  32 Main Unit 2", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			html := strings.Replace(fixture, tc.old, tc.replacement, 1)
			site := newCartSite()
			site.page = html
			useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/gp/your-account/order-details" {
					site.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/html")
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
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			if err := b.Preview(ctx, pair, Item{ASIN: "B000ABC123"}); (err == nil) != tc.want || site.submits.Load() != 0 {
				t.Fatalf("preview submitted %d, error %v", site.submits.Load(), err)
			}
			got, err := b.Place(ctx, pair, Item{ASIN: "B000ABC123"})
			if !tc.want {
				if err == nil || got != "" || ctx.Err() != nil || site.submits.Load() != 0 {
					t.Fatalf("expected rejection, got %q, %v", got, err)
				}
				return
			}
			if err != nil || got != id || site.submits.Load() != 1 {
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
