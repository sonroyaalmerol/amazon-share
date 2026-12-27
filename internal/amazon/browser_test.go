package amazon

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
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
<div><div data-component="shipmentStatus"><h4 class="od-status-message">Out for delivery today</h4><div class="od-status-message"></div></div><a href="/dp/B000ABC123?ref=x">Item</a><a href="/gp/product/B000GHI789">Item</a></div>`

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

func preview(ctx context.Context, b *Browser, pair Pair, lines []Line) error {
	_, err := b.Quote(ctx, pair, lines, nil)
	return err
}

const fixtureTotalCents = 1210

func confirmedQuote(lines []Line, totalCents int) Quote {
	quote := Quote{TotalCents: totalCents}
	for _, line := range lines {
		quote.Shipments = append(quote.Shipments, Shipment{ASINs: []string{line.ASIN}})
	}
	return quote
}

func singleLine(asin string) []Line {
	return []Line{{Item: Item{ASIN: asin}, Quantity: 1}}
}

func twoLines() []Line {
	return []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 2},
	}
}

type cartSite struct {
	cart            *cartServer
	page            string
	submits         atomic.Int32
	mu              sync.Mutex
	bought          []string
	badAddress      bool
	badConfirmation bool
	hideNumber      bool
	brokenHistory   bool
	history         []listedOrder
	placed          []listedOrder
	customize       bool
	blockSubmit     time.Duration
	submitClicks    atomic.Int32
	cancel          func()
	onCheckout      func(cart *cartServer)
	onSubmit        func(cart *cartServer)
	omitItem        string
	itemQuantities  map[string]int
	lines           []Line
}

func newCartSite(rows ...cartFixtureRow) *cartSite {
	return &cartSite{cart: &cartServer{checkoutPath: "/checkout", rows: rows}, page: fixture, lines: singleLine("B000ABC123")}
}

func addOrderLine(cart *cartServer, asin string) {
	id := rowAdded
	if asin != "B000ABC123" {
		id = "ROWADDED" + asin
	}
	cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
		return append(rows, cartFixtureRow{id: id, asin: asin, quantity: 1, selected: true})
	})
}

func (c *cartSite) checkoutPage() string {
	page := c.page
	if c.badAddress {
		page = strings.Replace(page, `Alex  32 Main`, `Alex  32 Main Unit 2`, 1)
	}
	if c.blockSubmit > 0 {
		page = strings.Replace(page, `onclick="location.href='/submitted'"`, fmt.Sprintf(`onclick="var click=new XMLHttpRequest();click.open('GET','/submit-click',false);click.send();var end=Date.now()+%d;while(Date.now()<end);location.href='/submitted'"`, c.blockSubmit.Milliseconds()), 1)
	}
	var items strings.Builder
	for _, row := range c.cart.tickedRows() {
		if row.asin == c.omitItem {
			continue
		}
		quantity := row.quantity
		if value, ok := c.itemQuantities[row.asin]; ok {
			quantity = value
		}
		fmt.Fprintf(&items, `<div data-asin="%s"><span class="quantity">%d</span></div>`, row.asin, quantity)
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
	case "/gp/cart/view.html", "/tick", "/save", "/delete", "/decoy", "/move-back", "/change":
		c.cart.ServeHTTP(w, r)
	case "/dp/B000ABC123", "/dp/B000DEF456", "/dp/B000GHI789":
		asin := strings.TrimPrefix(r.URL.Path, "/dp/")
		if c.customize {
			io.WriteString(w, strings.ReplaceAll(customProduct, "B000ABC123", asin))
			return
		}
		product, _, _ := strings.Cut(c.page, `<input type="button" name="proceedToRetailCheckout"`)
		product = strings.ReplaceAll(product, "B000ABC123", asin)
		io.WriteString(w, strings.ReplaceAll(product, "'/cart'", "'/cart?asin="+asin+"'"))
	case "/customization/form":
		io.WriteString(w, customForm)
	case "/add":
		addOrderLine(c.cart, "B000ABC123")
	case "/cart":
		asin := r.URL.Query().Get("asin")
		if asin == "" {
			asin = "B000ABC123"
		}
		addOrderLine(c.cart, asin)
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
	case "/submit-click":
		c.submitClicks.Add(1)
	case "/submitted":
		c.submits.Add(1)
		c.recordPurchase()
		if c.onSubmit != nil {
			c.onSubmit(c.cart)
		}
		if c.hideNumber {
			c.mu.Lock()
			c.history = append(c.placed, c.history...)
			c.mu.Unlock()
			http.Redirect(w, r, "/gp/buy/thankyou/handlers/display.html?purchaseId=703-8640409-5012201", http.StatusSeeOther)
			return
		}
		if c.badConfirmation {
			io.WriteString(w, `<div id="order-number">Order # 123</div>`)
			return
		}
		io.WriteString(w, `<div id="order-number">Order # 123-1234567-7654321</div>`)
	case "/gp/buy/thankyou/handlers/display.html":
		io.WriteString(w, `<div id="widget-purchaseConfirmationStatus"><h4><div class="a-box a-alert-inline a-alert-inline-success"><h4 class="a-alert-heading">Order placed, thanks!</h4></div></h4></div>
			<a href="/order?purchaseId=703-8640409-5012201">Review recent orders</a>`)
	case "/gp/your-account/order-history":
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.brokenHistory {
			return
		}
		if len(c.history) == 0 {
			io.WriteString(w, `<span>0 orders placed in the past 3 months</span>`)
		}
		for _, o := range c.history {
			fmt.Fprintf(w, `<div class="order-card js-order-card"><div class="yohtmlc-order-id"><span>Order #</span> <span>%s</span></div><a href="/your-orders/order-details?orderID=%[1]s">Details</a>`, o.ID)
			for _, asin := range o.ASINs {
				fmt.Fprintf(w, `<a href="/dp/%s?ref_=x">Item</a>`, asin)
			}
			io.WriteString(w, `</div>`)
		}
	default:
		http.NotFound(w, r)
	}
}

var (
	sharedSlots   = make(chan struct{}, 4)
	sharedOnce    sync.Once
	sharedBrowser *Browser
	sharedProfile string
	sharedSkip    error
	sharedErr     error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if sharedBrowser != nil {
		sharedBrowser.Close()
	}
	if sharedProfile != "" {
		os.RemoveAll(sharedProfile)
	}
	os.Exit(code)
}

func sharedHexium(t *testing.T) *Browser {
	t.Helper()
	sharedOnce.Do(func() {
		if _, sharedSkip = hexiumBinary(""); sharedSkip != nil {
			return
		}
		sharedProfile, sharedErr = os.MkdirTemp("", "amazon-share-hexium")
		if sharedErr != nil {
			return
		}
		sharedBrowser, sharedErr = Open(Config{Profile: sharedProfile, AllowCanadianDollarSign: true, disableComponentUpdate: true}, false)
	})
	if sharedSkip != nil {
		t.Skip(sharedSkip)
	}
	if sharedErr != nil {
		t.Fatal(sharedErr)
	}
	return sharedBrowser
}

func testBrowser(t *testing.T) *Browser {
	t.Helper()
	base := sharedHexium(t)
	sharedSlots <- struct{}{}
	t.Cleanup(func() { <-sharedSlots })
	incognito, err := base.client.Incognito()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := (proto.TargetDisposeBrowserContext{BrowserContextID: incognito.BrowserContextID}).Call(base.client); err != nil {
			t.Errorf("want the test browser context disposed, got %v", err)
		}
	})
	b := *base
	b.client = incognito
	return &b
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

const (
	orphanProfileEnv = "AMAZON_SHARE_ORPHAN_PROFILE"
	orphanExitEnv    = "AMAZON_SHARE_ORPHAN_EXIT"
	orphanPIDPrefix  = "ORPHAN_PID="
)

func TestOrphanedHexiumHelper(t *testing.T) {
	profile := os.Getenv(orphanProfileEnv)
	if profile == "" {
		t.Skip("helper process for TestHexiumOrphans")
	}
	b, err := Open(Config{Profile: profile, disableComponentUpdate: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	fmt.Printf("%s%d\n", orphanPIDPrefix, b.pid)
	switch os.Getenv(orphanExitEnv) {
	case "kill":
		syscall.Kill(os.Getpid(), syscall.SIGKILL)
	}
	<-make(chan struct{})
}

func runOrphanedHexium(t *testing.T, exit string, args ...string) (int, string, syscall.WaitStatus) {
	t.Helper()
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	profile := t.TempDir()
	cmd := exec.Command(os.Args[0], append([]string{"-test.run=^TestOrphanedHexiumHelper$"}, args...)...)
	cmd.Env = append(os.Environ(), orphanProfileEnv+"="+profile, orphanExitEnv+"="+exit)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cmd.Process.Kill()
		for _, pid := range profileProcesses(profile) {
			syscall.Kill(pid, syscall.SIGKILL)
		}
	})
	pid := 0
	scanner := bufio.NewScanner(stdout)
	for scanner.Scan() {
		if value, found := strings.CutPrefix(scanner.Text(), orphanPIDPrefix); found {
			pid, err = strconv.Atoi(value)
			if err != nil {
				t.Fatal(err)
			}
			break
		}
	}
	if pid == 0 {
		t.Fatal("helper did not report a Hexium pid")
	}
	waitErr := cmd.Wait()
	var exitErr *exec.ExitError
	if !errors.As(waitErr, &exitErr) {
		t.Fatalf("want the helper to end with an exit status, got %v", waitErr)
	}
	return pid, profile, exitErr.Sys().(syscall.WaitStatus)
}

func waitForNoHexium(t *testing.T, pid int, profile string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		alive := processRunning(pid)
		left := profileProcesses(profile)
		if !alive && len(left) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("want Hexium pid %d and every process on its profile gone after the parent ended, still running: pid alive %v, profile processes %v", pid, alive, left)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func processRunning(pid int) bool {
	stat, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	fields := strings.Fields(string(stat))
	return len(fields) > 2 && fields[2] != "Z"
}

func profileProcesses(profile string) []int {
	entries, _ := filepath.Glob("/proc/[0-9]*/cmdline")
	var pids []int
	for _, entry := range entries {
		cmdline, err := os.ReadFile(entry)
		if err != nil || !bytes.Contains(cmdline, []byte(profile)) {
			continue
		}
		pid, err := strconv.Atoi(filepath.Base(filepath.Dir(entry)))
		if err == nil {
			pids = append(pids, pid)
		}
	}
	return pids
}

func TestHexiumOrphansAfterKill(t *testing.T) {
	pid, profile, status := runOrphanedHexium(t, "kill")
	if status.Signal() != syscall.SIGKILL {
		t.Fatalf("want the helper ended by SIGKILL, got status %v", status)
	}
	waitForNoHexium(t, pid, profile)
}

func TestHexiumOrphansAfterTestTimeout(t *testing.T) {
	pid, profile, status := runOrphanedHexium(t, "hang", "-test.timeout=10s")
	if status.ExitStatus() != 2 {
		t.Fatalf("want the helper to exit 2 after the test timeout panic, got status %v", status)
	}
	waitForNoHexium(t, pid, profile)
}

func openTestBrowser(t *testing.T) *Browser {
	t.Helper()
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	b, err := Open(Config{Profile: t.TempDir(), disableComponentUpdate: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

func TestCloseKillsStoppedHexium(t *testing.T) {
	b := openTestBrowser(t)
	b.limits.closeWait = 200 * time.Millisecond
	b.limits.shutdownWait = 200 * time.Millisecond
	if err := syscall.Kill(b.pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	b.Close()
	if syscall.Kill(b.pid, 0) == nil {
		t.Fatalf("want Close to kill a stopped Hexium pid %d that ignores shutdown, the pid still exists", b.pid)
	}
}

func TestLaunchKillsHexiumWhenStderrCloses(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "pid")
	script := "echo $$ > " + pidFile + "; exec 2>&-; exec sleep 30"
	if _, _, err := launchHexium("/bin/sh", []string{"-c", script}); err == nil {
		t.Fatal("want an error when the browser closes stderr without its DevTools address, got nil")
	}
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("want browser pid %d reaped before launch returns, got %v", pid, err)
	}
}

func TestLaunchWaitsForBrowserNotInheritedStderr(t *testing.T) {
	script := "trap 'exit 0' USR1; sleep 30 & echo ws://localhost >&2; wait"
	process, _, err := launchHexium("/bin/sh", []string{"-c", script})
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.Kill(-process.pid, syscall.SIGKILL)
	if err := syscall.Kill(process.pid, syscall.SIGUSR1); err != nil {
		t.Fatal(err)
	}
	if !process.waitForExit(2 * time.Second) {
		t.Fatal("browser exit blocked by a child holding stderr")
	}
}

func hangingOrigin(t *testing.T) (string, <-chan struct{}) {
	t.Helper()
	arrived := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case arrived <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() { close(release) })
	return server.URL, arrived
}

func tabCount(t *testing.T, b *Browser) int {
	t.Helper()
	pages, err := b.client.Pages()
	if err != nil {
		t.Fatal(err)
	}
	return len(pages)
}

type targetLog struct {
	mu        sync.Mutex
	created   []proto.TargetTargetID
	destroyed map[proto.TargetTargetID]bool
}

func watchTargets(b *Browser) *targetLog {
	tabs := &targetLog{destroyed: map[proto.TargetTargetID]bool{}}
	events := b.client.Event()
	go func() {
		for msg := range events {
			var created proto.TargetTargetCreated
			var destroyed proto.TargetTargetDestroyed
			tabs.mu.Lock()
			if msg.Load(&created) {
				tabs.created = append(tabs.created, created.TargetInfo.TargetID)
			}
			if msg.Load(&destroyed) {
				tabs.destroyed[destroyed.TargetID] = true
			}
			tabs.mu.Unlock()
		}
	}()
	return tabs
}

func waitTabsClosed(t *testing.T, tabs *targetLog) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		tabs.mu.Lock()
		open := 0
		for _, id := range tabs.created {
			if !tabs.destroyed[id] {
				open++
			}
		}
		created := len(tabs.created)
		tabs.mu.Unlock()
		if created > 0 && open == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("want the tab opened by the call created and then closed within 5 seconds, got %d created and %d still open", created, open)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func waitForTabCount(t *testing.T, b *Browser, want int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		got := tabCount(t, b)
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("want the tab count back at %d within 5 seconds, got %d", want, got)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestCancelledOpenLeavesNoTab(t *testing.T) {
	b := openTestBrowser(t)
	pair := Pair{"Alex 32 Main", "Visa 1234"}
	for _, tc := range []struct {
		name string
		run  func(ctx context.Context, b *Browser) error
	}{
		{"check", func(ctx context.Context, b *Browser) error {
			_, err := b.Check(ctx)
			return err
		}},
		{"quote", func(ctx context.Context, b *Browser) error {
			_, err := b.Quote(ctx, pair, singleLine("B000ABC123"), nil)
			return err
		}},
		{"ticks before submit", func(ctx context.Context, b *Browser) error {
			s := session{browser: b, owned: []ownedRow{{cartRowRef: cartRowRef{RowID: rowAdded}, ASIN: "B000ABC123", Units: 1}}}
			return s.cartTicksOwned(ctx)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			origin, arrived := hangingOrigin(t)
			b.origin = origin
			before := tabCount(t, b)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			done := make(chan error, 1)
			go func() { done <- tc.run(ctx, b) }()
			select {
			case <-arrived:
			case <-time.After(10 * time.Second):
				t.Fatal("want the page request to reach the server before the cancel")
			}
			cancel()
			if err := <-done; err == nil {
				t.Fatal("want an error from a cancelled open, got nil")
			}
			waitForTabCount(t, b, before)
		})
	}
}

func TestOpenedTabDeliversEventsAfterOpenContextCancel(t *testing.T) {
	b := openTestBrowser(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	t.Cleanup(server.Close)
	ctx, cancel := context.WithCancel(t.Context())
	p, err := b.openTab(ctx, "about:blank")
	if err != nil {
		t.Fatal(err)
	}
	defer (&session{page: p}).close()
	cancel()
	page := p.Context(t.Context())
	events := page.Event()
	loaded := make(chan struct{})
	go func() {
		for msg := range events {
			if msg.Load(proto.PageLoadEventFired{}) {
				close(loaded)
				return
			}
		}
	}()
	if err := page.Navigate(server.URL); err != nil {
		t.Fatalf("want the opened tab to navigate after its open context was cancelled, got %v", err)
	}
	select {
	case <-loaded:
	case <-time.After(10 * time.Second):
		t.Fatal("want the opened tab to deliver its load event after its open context was cancelled, got none within 10 seconds")
	}
}

func TestCancelledStalledCreateReturnsPromptly(t *testing.T) {
	b := openTestBrowser(t)
	before := tabCount(t, b)
	tabs := watchTargets(b)
	if err := syscall.Kill(b.pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(b.pid, syscall.SIGCONT) })
	inFlight := make(chan struct{})
	b.create = func(ctx context.Context) (*proto.TargetCreateTargetResult, error) {
		close(inFlight)
		return proto.TargetCreateTarget{URL: "about:blank", BrowserContextID: b.client.BrowserContextID}.Call(b.client.Context(ctx))
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := b.openTab(ctx, "about:blank")
		done <- err
	}()
	select {
	case <-inFlight:
	case <-time.After(10 * time.Second):
		t.Fatal("want the tab create to start before the cancel, still not started after 10 seconds")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want openTab to return context.Canceled when cancelled while Hexium is stopped, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("want openTab to return at once after its context is cancelled while Hexium is stopped, still blocked after 2 seconds")
	}
	syscall.Kill(b.pid, syscall.SIGCONT)
	waitTabsClosed(t, tabs)
	waitForTabCount(t, b, before)
}

func TestCancelDuringAttachReturnsPromptly(t *testing.T) {
	b := openTestBrowser(t)
	b.limits.tabOpenWait = 30 * time.Second
	before := tabCount(t, b)
	tabs := watchTargets(b)
	attaching := make(chan struct{})
	b.attach = func(ctx context.Context, id proto.TargetTargetID) (*rod.Page, error) {
		if err := syscall.Kill(b.pid, syscall.SIGSTOP); err != nil {
			return nil, err
		}
		close(attaching)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	t.Cleanup(func() { syscall.Kill(b.pid, syscall.SIGCONT) })
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := b.openTab(ctx, "about:blank")
		done <- err
	}()
	select {
	case <-attaching:
	case <-time.After(10 * time.Second):
		t.Fatal("want the tab attach to start before the cancel, still not started after 10 seconds")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want openTab to return context.Canceled when cancelled during the attach, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("want openTab to return at once after its context is cancelled during the attach while Hexium is stopped, still blocked after 2 seconds")
	}
	syscall.Kill(b.pid, syscall.SIGCONT)
	waitTabsClosed(t, tabs)
	waitForTabCount(t, b, before)
}

func TestTabPastAttachLimitLeavesNoTab(t *testing.T) {
	b := openTestBrowser(t)
	b.limits.tabOpenWait = 3 * time.Second
	b.attach = func(ctx context.Context, id proto.TargetTargetID) (*rod.Page, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	before := tabCount(t, b)
	tabs := watchTargets(b)
	_, err := b.openTab(t.Context(), "about:blank")
	if !errors.Is(err, errTabAttachLimit) {
		t.Fatalf("want errTabAttachLimit when the tab attach runs past its open limit, got %v", err)
	}
	waitTabsClosed(t, tabs)
	waitForTabCount(t, b, before)
}

func TestOpenTabStalledCreateLeavesNoTab(t *testing.T) {
	b := openTestBrowser(t)
	b.limits.tabOpenWait = 200 * time.Millisecond
	before := tabCount(t, b)
	tabs := watchTargets(b)
	if err := syscall.Kill(b.pid, syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { syscall.Kill(b.pid, syscall.SIGCONT) })
	done := make(chan error, 1)
	go func() {
		_, err := b.openTab(t.Context(), "about:blank")
		done <- err
	}()
	select {
	case err := <-done:
		if !errors.Is(err, errTabCreateLimit) {
			t.Fatalf("want errTabCreateLimit when Hexium does not answer the create, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("want openTab to return within its open limit while Hexium is stopped, still blocked after 10 seconds")
	}
	syscall.Kill(b.pid, syscall.SIGCONT)
	waitTabsClosed(t, tabs)
	waitForTabCount(t, b, before)
}

func TestZeroLimitsKeepProductionValues(t *testing.T) {
	t.Parallel()
	var zero limits
	if got := valueOr(zero.step, stepTimeout); got != 15*time.Second {
		t.Fatalf("want the step limit 15s when unset, got %v", got)
	}
	if got := zero.quoteSettleMs(); got != 1000 {
		t.Fatalf("want the quote settle 1000ms when unset, got %d", got)
	}
	if got := zero.cardChangeMs(); got != 2000 {
		t.Fatalf("want the card change interval 2000ms when unset, got %d", got)
	}
	if got := timeoutLimit(zero.order, 2); got != 4*time.Minute {
		t.Fatalf("want the order timeout 4m for two lines when unset, got %v", got)
	}
	if got := timeoutLimit(zero.restore, 2); got != 4*time.Minute {
		t.Fatalf("want the restore timeout 4m for two lines when unset, got %v", got)
	}
}

func TestTimeoutLimitUsesSetValue(t *testing.T) {
	t.Parallel()
	if got := timeoutLimit(3*time.Second, 2); got != 3*time.Second {
		t.Fatalf("want the set limit 3s to win over the order timeout, got %v", got)
	}
}

func TestStepNotRunMatchesOnlyBeforeTheClick(t *testing.T) {
	t.Parallel()
	ctxErr := context.DeadlineExceeded
	before := &stepNotRun{step: "submit", message: "waiting for submit", cause: ctxErr}
	if !errors.Is(before, errStepNotRun) {
		t.Fatal("want a step that never ran to match errStepNotRun, got no match")
	}
	after := &stepNotRun{step: "submit", message: "waiting for submit", cause: ctxErr, maybeRan: true}
	if errors.Is(after, errStepNotRun) {
		t.Fatal("want a step that may have run to not match errStepNotRun, so submit does not report the purchase as unsubmitted")
	}
	if !errors.Is(after, context.DeadlineExceeded) {
		t.Fatal("want a step that may have run to keep the deadline cause, got no match")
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
	t.Run("signed in with items in cart counts them", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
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
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.cart.checkoutPath = "/checkout/byg/"
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if err := preview(ctx, b, pair, singleLine("B000ABC123")); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("preview restores other ticks and removes its item", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if err := preview(ctx, b, pair, singleLine("B000ABC123")); err != nil {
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
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		got, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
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
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		)
		site.badAddress = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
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
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		site := newCartSite()
		site.cancel = cancel
		useOrigin(t, b, site)
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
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
	t.Run("same-ASIN row is saved and moved back", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		if err := preview(ctx, b, pair, singleLine("B000ABC123")); err != nil {
			t.Fatal(err)
		}
		if site.cart.saves.Load() != 1 || site.cart.moves.Load() != 1 {
			t.Fatalf("want the same-ASIN row saved once and moved back once, got %d saves and %d moves", site.cart.saves.Load(), site.cart.moves.Load())
		}
		if len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want the saved same-ASIN row back in the active cart after restore, got saved %v", site.cart.savedASINs())
		}
		restored := site.cart.rowsForASIN("B000ABC123")
		if len(restored) != 1 || restored[0].selected {
			t.Fatalf("want the saved same-ASIN row back unticked, got %+v", restored)
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("same-ASIN row stays saved when own row is left after submit", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.badConfirmation = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		var kept *keptSavedRows
		if !errors.As(err, &kept) || !slices.Equal(kept.ASINs, []string{"B000ABC123"}) {
			t.Fatalf("want keptSavedRows naming B000ABC123 for the kept saved row, got %v", err)
		}
		if site.cart.moves.Load() != 0 {
			t.Fatalf("want no move back while its own row is still active, got %d moves", site.cart.moves.Load())
		}
		if !slices.Equal(site.cart.savedASINs(), []string{"B000ABC123"}) {
			t.Fatalf("want the same-ASIN row left in Save for later, got %v", site.cart.savedASINs())
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("cleanup failure keeps same-ASIN row saved", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.cart.brokenDelete = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		if !errors.Is(err, errCartNotCleared) || !errors.Is(err, errSavedNotRestored) {
			t.Fatalf("want errCartNotCleared and errSavedNotRestored when cleanup fails beside a saved same-ASIN row, got %v", err)
		}
		if site.cart.moves.Load() != 0 {
			t.Fatalf("want no move back while its own row is still active, got %d moves", site.cart.moves.Load())
		}
		if !slices.Equal(site.cart.savedASINs(), []string{"B000ABC123"}) {
			t.Fatalf("want the saved same-ASIN row left in Save for later so units do not merge, got %v", site.cart.savedASINs())
		}
	})
	t.Run("failed add with cleanup failure keeps same-ASIN row saved", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false})
		site.customize = true
		site.cart.brokenDelete = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, []Line{{Item: Item{ASIN: "B000ABC123", Customization: map[string]string{"Message": "Sample"}, AcceptTerms: true}, Quantity: 1}})
		if !errors.Is(err, errConfigureVerification) || !errors.Is(err, errCartNotCleared) || !errors.Is(err, errSavedNotRestored) {
			t.Fatalf("want errConfigureVerification, errCartNotCleared and errSavedNotRestored when a failed add leaves cleanup stuck, got %v", err)
		}
		if site.cart.moves.Load() != 0 {
			t.Fatalf("want no move back while its own row is still active, got %d moves", site.cart.moves.Load())
		}
		if !slices.Equal(site.cart.savedASINs(), []string{"B000ABC123"}) {
			t.Fatalf("want the saved same-ASIN row left in Save for later so units do not merge, got %v", site.cart.savedASINs())
		}
	})
	t.Run("tick restore failure still moves saved row back", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.onCheckout = func(cart *cartServer) {
			cart.rejectTick(rowTicked)
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		if err := preview(ctx, b, pair, singleLine("B000ABC123")); err == nil {
			t.Fatal("want the tick restore failure to fail the preview")
		}
		if site.cart.moves.Load() != 1 {
			t.Fatalf("want the saved row moved back despite the tick restore failure, got %d moves", site.cart.moves.Load())
		}
		if len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want no saved rows left when the tick restore failed, got %v", site.cart.savedASINs())
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want its own row removed after preview")
		}
		restored := site.cart.rowsForASIN("B000ABC123")
		if len(restored) != 1 || restored[0].selected {
			t.Fatalf("want the saved same-ASIN row back unticked, got %+v", restored)
		}
	})
	t.Run("move back runs on its own timeout after the tick restore exhausts restore timeout", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		b.limits.restore = 50 * time.Millisecond
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.onCheckout = func(cart *cartServer) {
			cart.rejectTick(rowTicked)
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		if err == nil || errors.Is(err, errSavedNotRestored) {
			t.Fatalf("want only the tick restore failure when the move back still has its own timeout after restore expires, got %v", err)
		}
		if len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want the saved row moved back after the tick restore used up restore timeout, got saved %v", site.cart.savedASINs())
		}
		restored := site.cart.rowsForASIN("B000ABC123")
		if len(restored) != 1 || restored[0].selected {
			t.Fatalf("want the saved same-ASIN row back unticked despite the expired restore timeout, got %+v", restored)
		}
	})
	t.Run("purchase moves saved same-ASIN row back", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.onSubmit = func(cart *cartServer) {
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				return slices.DeleteFunc(rows, func(row cartFixtureRow) bool { return row.id == rowAdded })
			})
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		got, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if err != nil || got != id {
			t.Fatalf("want order %s, got %q, %v", id, got, err)
		}
		if site.cart.moves.Load() != 1 || len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want the saved same-ASIN row moved back after the purchase, got %d moves and saved %v", site.cart.moves.Load(), site.cart.savedASINs())
		}
		restored := site.cart.rowsForASIN("B000ABC123")
		if len(restored) != 1 {
			t.Fatalf("want the saved row back in the active cart once the bought row left, got %+v", restored)
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("purchase logs a move back failure and returns the order id", func(t *testing.T) {
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false})
		site.cart.brokenMoveBack = true
		useOrigin(t, b, site)
		var logs strings.Builder
		previous := log.Writer()
		log.SetOutput(io.MultiWriter(previous, &logs))
		defer log.SetOutput(previous)
		ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
		defer cancel()
		got, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if err != nil || got != id {
			t.Fatalf("want order %s despite the failed move back, got %q, %v", id, got, err)
		}
		if !strings.Contains(logs.String(), errSavedNotRestored.Error()) {
			t.Fatalf("want the failed saved move back logged after a placed order, got %q", logs.String())
		}
		if !slices.Equal(site.cart.savedASINs(), []string{"B000ABC123"}) {
			t.Fatalf("want the saved row left in Save for later when the move back fails, got %v", site.cart.savedASINs())
		}
	})
	t.Run("unidentified saved row stops before adding", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.cart.saveCancel = cancel
		site.cart.concurrentSavedASIN = "B000ABC123"
		useOrigin(t, b, site)
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		if !errors.Is(err, errSavedUnidentified) || !errors.Is(err, errVerification) {
			t.Fatalf("want errSavedUnidentified and errVerification when the saved row cannot be identified, got %v", err)
		}
		if site.cart.deletes.Load() != 0 {
			t.Fatalf("want no delete when adding never started, got %d deletes", site.cart.deletes.Load())
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("cancelled save keeps the remaining same-ASIN row active", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		site.cart.saveCancel = cancel
		useOrigin(t, b, site)
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		if !errors.Is(err, context.Canceled) || errors.Is(err, errSavedNotRestored) {
			t.Fatalf("want the canceled save failure without errSavedNotRestored, got %v", err)
		}
		if site.cart.moves.Load() != 1 {
			t.Fatalf("want the one saved row moved back, got %d moves", site.cart.moves.Load())
		}
		if ids := site.cart.savedASINs(); len(ids) != 0 {
			t.Fatalf("want no saved rows left, got %v", ids)
		}
		rows := site.cart.rowsForASIN("B000ABC123")
		if len(rows) != 2 {
			t.Fatalf("want both same-ASIN rows back in the active cart, got %+v", rows)
		}
		ticked := 0
		for _, row := range rows {
			if row.id == rowOursTwo && row.selected {
				t.Fatalf("want the still-active original row kept unticked, got %+v", rows)
			}
			if row.id != rowOursTwo && row.selected {
				ticked++
			}
		}
		if ticked != 1 {
			t.Fatalf("want the moved-back originally ticked row ticked, got %+v", rows)
		}
	})
	t.Run("move back failure is reported", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		site.cart.brokenMoveBack = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		if !errors.Is(err, errSavedNotRestored) {
			t.Fatalf("want errSavedNotRestored for the failed saved row move back, got %v", err)
		}
		if !slices.Equal(site.cart.savedASINs(), []string{"B000ABC123"}) {
			t.Fatalf("want the same-ASIN row still in Save for later, got %v", site.cart.savedASINs())
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("total above confirmed quote removes own units and restores others", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(
			cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
		)
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents-1))
		if !errors.Is(err, errVerification) || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want errVerification without errCartNotCleared for the total above the quote, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit when the total is above the quote, got %d", site.submits.Load())
		}
		if site.cart.deletes.Load() != 1 {
			t.Fatalf("want exactly one delete of the order's own row, got %d", site.cart.deletes.Load())
		}
		if site.cart.moves.Load() != 1 {
			t.Fatalf("want exactly one move back of the saved same-ASIN row, got %d", site.cart.moves.Load())
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want the order's own row removed from the cart when no purchase button was clicked")
		}
		if len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want the same-ASIN row moved back from Save for later, got saved %v", site.cart.savedASINs())
		}
		restored := site.cart.rowsForASIN("B000ABC123")
		if len(restored) != 1 || restored[0].selected {
			t.Fatalf("want the same-ASIN row back in the cart unticked, got %+v", restored)
		}
		requireTickState(t, site.cart, rowTicked, true)
	})
	t.Run("submit check failure after passing preview removes own units and moves saved row back", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false})
		site.page = fixture + `<script>
let quoteCheck
Object.defineProperty(window, 'amazonShareQuoteCheck', {
  configurable: true,
  get() { return quoteCheck },
  set(value) {
    quoteCheck = value
    if (value !== undefined) return
    const quantity = document.querySelector('#spc-orders .quantity')
    if (quantity) quantity.textContent = '5'
  },
})
</script>`
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if !errors.Is(err, errNotSubmitted) || !errors.Is(err, errVerification) {
			t.Fatalf("want errNotSubmitted and errVerification when the submit check fails after a passing preview, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit when the submit check fails, got %d", site.submits.Load())
		}
		if site.cart.deletes.Load() != 1 {
			t.Fatalf("want exactly one delete of the order's own row, got %d", site.cart.deletes.Load())
		}
		if site.cart.moves.Load() != 1 {
			t.Fatalf("want exactly one move back of the saved same-ASIN row, got %d", site.cart.moves.Load())
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want the order's own row removed from the cart when the submit check fails")
		}
		if len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want the saved same-ASIN row moved back, got saved %v", site.cart.savedASINs())
		}
	})
	t.Run("submit timeout before any click removes own units and moves saved row back", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(cartFixtureRow{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false})
		site.page = fixture + `<script>
let quoteCheck
Object.defineProperty(window, 'amazonShareQuoteCheck', {
  configurable: true,
  get() { return quoteCheck },
  set(value) {
    quoteCheck = value
    if (value !== undefined) return
    const button = document.getElementById('submitOrderButtonId')
    if (button) button.remove()
  },
})
</script>`
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if !errors.Is(err, errNotSubmitted) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want errNotSubmitted and context.DeadlineExceeded when the submit button never appears, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit when the submit step times out before any click, got %d", site.submits.Load())
		}
		if site.cart.deletes.Load() != 1 {
			t.Fatalf("want exactly one delete of the order's own row, got %d", site.cart.deletes.Load())
		}
		if site.cart.moves.Load() != 1 {
			t.Fatalf("want exactly one move back of the saved same-ASIN row, got %d", site.cart.moves.Load())
		}
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want the order's own row removed from the cart after the submit timeout")
		}
		if len(site.cart.savedASINs()) != 0 {
			t.Fatalf("want the saved same-ASIN row moved back, got saved %v", site.cart.savedASINs())
		}
	})
	t.Run("row added mid-checkout prevents submit", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.onCheckout = func(cart *cartServer) {
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				return append(rows, cartFixtureRow{id: "ROWLATE000000000000000000000000006", asin: "B000OTHER03", quantity: 1, selected: true})
			})
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if !errors.Is(err, errVerification) {
			t.Fatalf("want errVerification when a second item is ticked on review, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit, got %d", site.submits.Load())
		}
		requireTickState(t, site.cart, "ROWLATE000000000000000000000000006", true)
	})
	t.Run("external tick after review prevents submit", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		const externalRow = "ROWLATE000000000000000000000000007"
		site := newCartSite()
		site.page = fixture + `<script>
let quoteCheck
let externalTicked = false
Object.defineProperty(window, 'amazonShareQuoteCheck', {
  configurable: true,
  get() { return quoteCheck },
  set(value) {
    const previous = quoteCheck
    quoteCheck = value
    if (value !== undefined || previous === undefined || externalTicked) return
    externalTicked = true
    const request = new XMLHttpRequest()
    request.open('POST', '/tick?id=` + externalRow + `&on=1', false)
    request.send()
  },
})
</script>`
		site.cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
			return append(rows, cartFixtureRow{id: externalRow, asin: "B000OTHER03", quantity: 1, selected: false})
		})
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if !errors.Is(err, errVerification) || !errors.Is(err, errNotSubmitted) {
			t.Fatalf("want errVerification and errNotSubmitted when a row outside the order is ticked after review, got %v", err)
		}
		if site.submits.Load() != 0 || len(site.boughtRows()) != 0 {
			t.Fatalf("want no purchase when a row outside the order is ticked after review, got %d submits and rows %v", site.submits.Load(), site.boughtRows())
		}
		requireTickState(t, site.cart, externalRow, true)
		if _, ok := site.cart.rowState(rowAdded); ok {
			t.Fatal("want the order's own row removed from the cart after the tick check fails")
		}
	})
	t.Run("quantity change mid-checkout prevents submit", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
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
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if !errors.Is(err, errVerification) {
			t.Fatalf("want errVerification when the line has two units on review, got %v", err)
		}
		if site.submits.Load() != 0 {
			t.Fatalf("want no submit, got %d", site.submits.Load())
		}
	})
	t.Run("submit attempt skips cleanup", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.badConfirmation = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		if _, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents)); err == nil {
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
	t.Run("submit click that outlasts the step keeps the purchase", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.blockSubmit = 5 * time.Second
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		_, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		var stuck *stepNotRun
		if !errors.As(err, &stuck) || stuck.step != "submit" {
			t.Fatalf("want stepNotRun for the submit step when the click outlasts the step, got %v", err)
		}
		if errors.Is(err, errNotSubmitted) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("want context.DeadlineExceeded without errNotSubmitted after a click that may have placed the order, got %v", err)
		}
		if site.submitClicks.Load() != 1 {
			t.Fatalf("want the submit click to run once before the step timed out, got %d", site.submitClicks.Load())
		}
		if site.cart.deletes.Load() != 0 {
			t.Fatalf("want no delete after a click that may have placed the order, got deletes %d", site.cart.deletes.Load())
		}
	})
	t.Run("cleanup failure is reported", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.cart.brokenDelete = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		if !errors.Is(err, errCartNotCleared) || site.cart.deletes.Load() != 1 {
			t.Fatalf("want errCartNotCleared after one delete, got deletes %d error %v", site.cart.deletes.Load(), err)
		}
	})
	t.Run("checkout and cleanup failures are both kept", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.badAddress = true
		site.cart.brokenDelete = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, singleLine("B000ABC123"))
		var failed *stepFailure
		if !errors.Is(err, errVerification) || !errors.Is(err, errCartNotCleared) || !errors.As(err, &failed) || failed.step != "addressChoose" || site.cart.deletes.Load() != 1 {
			t.Fatalf("want failed addressChoose, errVerification and errCartNotCleared after one delete, got deletes %d error %v", site.cart.deletes.Load(), err)
		}
	})
	t.Run("configure failure after add still clears", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite()
		site.customize = true
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		err := preview(ctx, b, pair, []Line{{Item: Item{ASIN: "B000ABC123", Customization: map[string]string{"Message": "Sample"}, AcceptTerms: true}, Quantity: 1}})
		if !errors.Is(err, errConfigureVerification) || errors.Is(err, errCartNotCleared) {
			t.Fatalf("want errConfigureVerification without errCartNotCleared, got %v", err)
		}
		if site.cart.deletes.Load() != 1 {
			t.Fatalf("want one delete so the configure failure leaves the cart empty; got deletes %d", site.cart.deletes.Load())
		}
	})
	t.Run("restore failure after purchase still returns the order id", func(t *testing.T) {
		t.Parallel()
		b := testBrowser(t)
		b.limits.step = 3 * time.Second
		site := newCartSite(cartFixtureRow{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true})
		site.onSubmit = func(cart *cartServer) {
			cart.rejectTick(rowTicked)
		}
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
		defer cancel()
		got, err := b.Place(ctx, pair, singleLine("B000ABC123"), confirmedQuote(singleLine("B000ABC123"), fixtureTotalCents))
		if err != nil || got != id {
			t.Fatalf("want order %s despite the failed restore, got %q, %v", id, got, err)
		}
		requireTickState(t, site.cart, rowTicked, false)
	})
	for _, tc := range []struct {
		name, old, replacement string
		want                   bool
		lines                  []Line
		omitItem               string
	}{
		{"exact order", "", "", true, nil, ""},
		{"other asin", `data-asin="B000ABC123"`, `data-asin="B000ABC124"`, false, nil, ""},
		{"two items", `class="quantity">1`, `class="quantity">2`, false, nil, ""},
		{"two lines", "", "", true, twoLines(), ""},
		{"missing line", "", "", false, twoLines(), "B000DEF456"},
		{"wrong line quantity", "", "", false, twoLines(), ""},
		{"credit", "Total", "Gift card", false, nil, ""},
		{"split payment", `id="payment-information">`, `id="payment-information">Mastercard ending in 8721`, false, nil, ""},
		{"applied balance", `id="payment-information">`, `id="payment-information">Gift card applied`, false, nil, ""},
		{"recurring", `data-asin="B000ABC123">`, `data-asin="B000ABC123">Subscribe &amp; Save`, false, nil, ""},
		{"foreign", "CDN$", "US$", false, nil, ""},
		{"ambiguous currency", "CDN$", "$", false, nil, ""},
		{"separate currency", "Total</td><td>CDN$", `Total <span class="payment-currency">CAD</span></td><td>$`, true, nil, ""},
		{"other card", "Visa 1234", "Visa 1235", false, nil, ""},
		{"other address", "Alex  32 Main", "Alex  32 Main Unit 2", false, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			b.limits.step = 3 * time.Second
			html := strings.Replace(fixture, tc.old, tc.replacement, 1)
			lines := tc.lines
			if lines == nil {
				lines = singleLine("B000ABC123")
			}
			site := newCartSite()
			site.page = html
			site.omitItem = tc.omitItem
			if tc.name == "wrong line quantity" {
				site.itemQuantities = map[string]int{"B000DEF456": 1}
			}
			useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/gp/your-account/order-details" {
					site.ServeHTTP(w, r)
					return
				}
				w.Header().Set("Content-Type", "text/html")
				if r.URL.Query().Get("orderID") == "123-1234567-7654324" {
					io.WriteString(w, strings.ReplaceAll(html, id, "123-1234567-7654324")+`<div><div data-component="shipmentStatus"><h4 class="od-status-message">Delivered to Alex 32 Main</h4></div><div><a href="/dp/B000DEF456"><img></a><a href="/dp/B000DEF456">Item</a></div></div>`)
					return
				}
				if r.URL.Query().Get("orderID") == "123-1234567-7654323" {
					html := strings.ReplaceAll(html, id, "123-1234567-7654323")
					io.WriteString(w, strings.ReplaceAll(html, "Out for delivery today", "Arriving tomorrow")+`<div data-component="shipmentStatus"><h4 class="od-status-message">Arriving Friday</h4></div>`)
					return
				}
				io.WriteString(w, html)
			}))
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			if err := preview(ctx, b, pair, lines); (err == nil) != tc.want || site.submits.Load() != 0 {
				t.Fatalf("preview submitted %d, error %v", site.submits.Load(), err)
			}
			got, err := b.Place(ctx, pair, lines, confirmedQuote(lines, fixtureTotalCents))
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
			tracking, err := b.Track(ctx, pair, "123-1234567-7654324")
			if err != nil || len(tracking) != 2 || tracking[0].Timing != "today" || tracking[1].Status != "delivered" || tracking[1].Timing != "" || tracking.Status() != "" {
				t.Fatalf("unexpected split tracking %+v: %v", tracking, err)
			}
			if !slices.Equal(tracking[0].ASINs, []string{"B000ABC123", "B000GHI789"}) || !slices.Equal(tracking[1].ASINs, []string{"B000DEF456"}) {
				t.Fatalf("items not matched to their packages: %+v", tracking)
			}
			if _, err = b.Status(ctx, pair, "123-1234567-7654324"); err == nil {
				t.Fatal("mixed shipment states accepted")
			}
		})
	}
}
