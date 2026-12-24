package amazon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-rod/rod/lib/proto"
)

const (
	cartDelayMS     = 600
	cartActiveLagMS = 300
)

type cartFixtureRow struct {
	id       string
	asin     string
	quantity int
	selected bool
}

type cartServer struct {
	mu            sync.Mutex
	rows          []cartFixtureRow
	saved         []string
	brokenSave    bool
	delayedLoad   bool
	bareEmpty     bool
	customEmpty   bool
	hiddenEmpty   bool
	hiddenCheck   bool
	laggingActive bool
	detachDelete  bool
	brokenDelete  bool
	lateDelete    bool
	saveCancel    func()
	checkoutPath  string
	failTick      string
	biasedLoad    int32
	countBias     int
	subtotalBias  int
	deletes       atomic.Int32
	saves         atomic.Int32
	ticks         atomic.Int32
	loads         atomic.Int32
	decoys        atomic.Int32
}

func subtotalLabel(units int) string {
	if units <= 0 {
		return "No items selected"
	}
	noun := "items"
	if units == 1 {
		noun = "item"
	}
	return fmt.Sprintf("Subtotal (%d %s):", units, noun)
}

func (c *cartServer) fragmentLocked() (string, int) {
	biased := c.biasedLoad > 0 && c.loads.Load() >= c.biasedLoad
	total := 0
	tickedUnits := 0
	var rows strings.Builder
	for index, row := range c.rows {
		total += row.quantity
		if row.selected {
			tickedUnits += row.quantity
		}
		checked := ""
		if row.selected {
			checked = " checked"
		}
		selected := "0"
		if row.selected {
			selected = "1"
		}
		deleteStyle := ""
		if c.lateDelete {
			deleteStyle = ` style="display:none"`
		}
		hiddenCheck := ""
		if c.hiddenCheck {
			hiddenCheck = `<span class="sc-item-check-checkbox-selector" style="display:none"><label><input type="checkbox" style="opacity:0" onclick="decoyClick(this)"></label></span>`
		}
		fmt.Fprintf(&rows, `<div class="sc-list-item" data-itemid="%s" data-asin="%s" data-quantity="%d" data-isselected="%s">`+
			`<span class="a-switch"><input type="checkbox" class="a-switch-input" checked onclick="decoyClick(this)"></span>`+
			hiddenCheck+
			`<span class="sc-item-check-checkbox-selector"><label><input type="checkbox"%s style="opacity:0" onclick="tick(this,'%s')"></label></span>`+
			`<form onsubmit="saveRow(event,'%s')"><input type="submit" name="submit.save-for-later.%d" value="Save for later"></form>`+
			`<form onsubmit="deleteRow(event,'%s')">`+
			`<input type="submit" name="submit.delete-active.%d" value="Delete"%s></form>`+
			`</div>`, row.id, row.asin, row.quantity, selected, checked, row.id, row.id, index, row.id, index, deleteStyle)
	}
	if biased {
		tickedUnits += c.subtotalBias
		total += c.countBias
	}
	active := fmt.Sprintf(`<div id="sc-active-cart" data-cart-total-item-count="%d">%s</div>`, total, rows.String())
	if len(c.rows) == 0 {
		switch {
		case c.customEmpty:
			active = `<div id="sc-active-cart" data-cart-total-item-count="0"></div><div id="custom-empty">Empty</div>`
		case c.hiddenEmpty:
			active = `<div id="sc-active-cart" data-cart-total-item-count="0"></div><div id="sc-empty-cart" style="display:none">Empty</div>`
		case c.bareEmpty:
			active = `<div id="sc-active-cart" data-cart-total-item-count="0"></div><div id="sc-empty-cart">Empty</div>`
		default:
			active = `<div id="sc-active-cart" data-cart-total-item-count="0"><div class="sc-empty-cart-header">Empty</div></div>`
		}
	}
	saved := `<div id="sc-saved-cart"></div>`
	if len(c.saved) > 0 {
		var block strings.Builder
		block.WriteString(`<div id="sc-saved-cart">`)
		for _, asin := range c.saved {
			fmt.Fprintf(&block, `<div class="sc-list-item" data-asin="%s">Saved</div>`, asin)
		}
		block.WriteString(`</div>`)
		saved = block.String()
	}
	label := `<span id="sc-subtotal-label-buybox">` + subtotalLabel(tickedUnits) + `</span>`
	return active + saved + label, total
}

func (c *cartServer) fragment() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	html, _ := c.fragmentLocked()
	return html
}

func (c *cartServer) script() string {
	return `<script>
function setLabel(units) {
  const label = document.querySelector('#sc-subtotal-label-buybox')
  if (!label) return
  label.textContent = units === 0 ? 'No items selected' : 'Subtotal (' + units + (units === 1 ? ' item' : ' items') + '):'
}
function delayed(url, done) {
  setTimeout(function() {
    const x = new XMLHttpRequest()
    x.open('POST', url, true)
    x.onload = function() { if (done) done(x.responseText) }
    x.send()
  }, ` + fmt.Sprint(cartDelayMS) + `)
}
function tick(box, id) {
  delayed('/tick?id=' + encodeURIComponent(id) + '&on=' + (box.checked ? '1' : '0'), function(body) {
    if (body === 'fail') { box.checked = !box.checked; return }
    setLabel(Number(body))
  })
}
function saveRow(event, id) {
  event.preventDefault()
  const row = event.target.closest('.sc-list-item')
  row.dataset.removed = 'true'
  row.style.display = 'none'
  const lagging = document.body.dataset.laggingActive
  delayed('/save?id=' + encodeURIComponent(id), function(body) {
    const state = JSON.parse(body)
    const active = document.querySelector('#sc-active-cart')
    document.getElementById('nav-cart-count').textContent = String(state.total)
    setLabel(state.selected)
    if (lagging) {
      setTimeout(function() { active.dataset.cartTotalItemCount = String(state.total) }, ` + fmt.Sprint(cartActiveLagMS) + `)
      return
    }
    active.dataset.cartTotalItemCount = String(state.total)
  })
}
function deleteRow(event, id) {
  event.preventDefault()
  const row = event.target.closest('.sc-list-item')
  if (` + fmt.Sprint(c.detachDelete) + `) {
    row.remove()
  } else {
    row.dataset.removed = 'true'
    row.style.display = 'none'
  }
  delayed('/delete?id=' + encodeURIComponent(id), function(body) {
    const state = JSON.parse(body)
    document.getElementById('nav-cart-count').textContent = String(state.total)
    document.querySelector('#sc-active-cart').dataset.cartTotalItemCount = String(state.total)
    setLabel(state.selected)
  })
}
function decoyClick(box) {
  const x = new XMLHttpRequest()
  x.open('POST', '/decoy', true)
  x.send()
}
if (` + fmt.Sprint(c.lateDelete) + `) {
  setTimeout(function() {
    document.querySelectorAll('#sc-active-cart input[type="submit"][value="Delete"]').forEach(function(box) { box.style.display = '' })
  }, ` + fmt.Sprint(cartDelayMS) + `)
}
</script>`
}

func (c *cartServer) render() string {
	c.loads.Add(1)
	c.mu.Lock()
	fragment, total := c.fragmentLocked()
	c.mu.Unlock()
	body := ""
	if c.laggingActive {
		body = ` data-lagging-active="1"`
	}
	head := `<!doctype html><html><body` + body + `><span id="nav-cart-count">` + fmt.Sprint(total) + `</span>`
	if c.delayedLoad {
		return head + `<div id="cart-root"></div>` + c.script() +
			`<script>setTimeout(function(){fetch('/cart-fragment').then(function(r){return r.text()}).then(function(html){document.getElementById('cart-root').innerHTML=html})},400)</script></body></html>`
	}
	return head + `<div id="cart-root">` + fragment + `</div>` + c.script() + c.checkoutButton() + `</body></html>`
}

func (c *cartServer) checkoutButton() string {
	if c.checkoutPath == "" {
		return ""
	}
	return `<input type="button" name="proceedToRetailCheckout" onclick="location.href='` + c.checkoutPath + `'">`
}

func (c *cartServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html")
	switch r.URL.Path {
	case "/gp/cart/view.html":
		io.WriteString(w, c.render())
	case "/cart-fragment":
		io.WriteString(w, c.fragment())
	case "/tick":
		c.ticks.Add(1)
		id := r.URL.Query().Get("id")
		on := r.URL.Query().Get("on") == "1"
		c.mu.Lock()
		if c.failTick == id && on {
			c.mu.Unlock()
			io.WriteString(w, "fail")
			return
		}
		for index := range c.rows {
			if c.rows[index].id == id {
				c.rows[index].selected = on
			}
		}
		units := 0
		for _, row := range c.rows {
			if row.selected {
				units += row.quantity
			}
		}
		c.mu.Unlock()
		io.WriteString(w, strconv.Itoa(units))
	case "/save":
		c.saves.Add(1)
		if c.saveCancel != nil {
			c.saveCancel()
		}
		io.WriteString(w, c.dropRow(r.URL.Query().Get("id"), !c.brokenSave, true))
	case "/decoy":
		c.decoys.Add(1)
	case "/delete":
		c.deletes.Add(1)
		io.WriteString(w, c.dropRow(r.URL.Query().Get("id"), !c.brokenDelete, false))
	}
}

func (c *cartServer) dropRow(id string, remove bool, save bool) string {
	total, selected := 0, 0
	c.mu.Lock()
	for _, row := range c.rows {
		if row.id == id {
			continue
		}
		total += row.quantity
		if row.selected {
			selected += row.quantity
		}
	}
	if remove {
		for index := range c.rows {
			if c.rows[index].id != id {
				continue
			}
			if save {
				c.saved = append(c.saved, c.rows[index].asin)
			}
			c.rows = append(c.rows[:index], c.rows[index+1:]...)
			break
		}
	}
	c.mu.Unlock()
	state, _ := json.Marshal(map[string]int{"total": total, "selected": selected})
	return string(state)
}

func (c *cartServer) edit(change func([]cartFixtureRow) []cartFixtureRow) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rows = change(c.rows)
}

func (c *cartServer) rejectTick(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failTick = id
}

func (c *cartServer) tickedRows() []cartFixtureRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ticked []cartFixtureRow
	for _, row := range c.rows {
		if row.selected {
			ticked = append(ticked, row)
		}
	}
	return ticked
}

func (c *cartServer) rowState(id string) (cartFixtureRow, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, row := range c.rows {
		if row.id == id {
			return row, true
		}
	}
	return cartFixtureRow{}, false
}

func (c *cartServer) savedASINs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string(nil), c.saved...)
}

func cartSession(t *testing.T, site *cartServer) (session, func()) {
	t.Helper()
	if _, err := hexiumBinary(""); err != nil {
		t.Skip(err)
	}
	b, err := Open(Config{Profile: t.TempDir(), disableComponentUpdate: true}, false)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(site)
	b.origin = server.URL
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + cartPath})
	if err != nil {
		cancel()
		server.Close()
		b.Close()
		t.Fatal(err)
	}
	s := session{page: p, browser: b, asin: "B000ABC123"}
	return s, func() {
		cancel()
		s.close()
		server.Close()
		b.Close()
	}
}

const (
	rowOurs     = "ROWOURS0000000000000000000000000001"
	rowTicked   = "ROWTICKED00000000000000000000000002"
	rowUnticked = "ROWUNTICKED000000000000000000000003"
	rowOursTwo  = "ROWOURSTWO000000000000000000000004"
)

func TestCartSnapshotReadsEmptyCart(t *testing.T) {
	site := &cartServer{bareEmpty: true}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("want no active rows on an empty cart, got %v", rows)
	}
}

func TestCartSnapshotHonoursEmptyOverride(t *testing.T) {
	site := &cartServer{customEmpty: true}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.browser.selectors = map[string]string{"empty": "#custom-empty"}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatalf("want no active rows when the custom empty marker is shown, got %v", rows)
	}
}

func TestCartSnapshotRejectsUnrenderedRows(t *testing.T) {
	site := &cartServer{biasedLoad: 1, countBias: -1, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.cartSnapshot(ctx); !errors.Is(err, errVerification) {
		t.Fatalf("want the snapshot rejected while the row total disagrees with the cart count, got %v", err)
	}
}

func TestCartSelectRejectsWrongSubtotal(t *testing.T) {
	site := &cartServer{biasedLoad: 1, subtotalBias: -1, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := s.cartSelect(ctx, rowOurs); !errors.Is(err, errVerification) {
		t.Fatalf("want cartSelected to reject the wrong subtotal with errVerification, got %v", err)
	}
	if site.loads.Load() != 2 {
		t.Fatalf("want the cart reloaded once to reach cartSelected, got %d loads", site.loads.Load())
	}
}

func TestCartSnapshotReadsActiveRows(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowUnticked, asin: "B000OTHER02", quantity: 2, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []cartRow{
		{ID: rowTicked, ASIN: "B000OTHER01", Quantity: 1, Ticked: true},
		{ID: rowUnticked, ASIN: "B000OTHER02", Quantity: 2, Ticked: false},
		{ID: rowOurs, ASIN: "B000ABC123", Quantity: 1, Ticked: true},
	}
	if len(rows) != len(want) {
		t.Fatalf("want %d active rows, got %v", len(want), rows)
	}
	for index := range want {
		if rows[index] != want[index] {
			t.Fatalf("row %d: want %+v, got %+v", index, want[index], rows[index])
		}
	}
	if site.deletes.Load() != 0 || site.saves.Load() != 0 || site.decoys.Load() != 0 {
		t.Fatalf("want snapshot to leave every row in place, got %d deletes, %d saves and %d decoy clicks",
			site.deletes.Load(), site.saves.Load(), site.decoys.Load())
	}
}

func TestCartSaveMovesOnlyOrderASIN(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowUnticked, asin: "B000OTHER02", quantity: 2, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.cartSave(ctx); err != nil {
		t.Fatal(err)
	}
	saved := site.savedASINs()
	if site.saves.Load() != 1 || len(saved) != 1 || saved[0] != "B000ABC123" {
		t.Fatalf("want one save of the order ASIN, got %d saves for %v", site.saves.Load(), saved)
	}
	if site.deletes.Load() != 0 || site.decoys.Load() != 0 {
		t.Fatalf("want no delete or decoy click during save, got %d deletes and %d decoy clicks",
			site.deletes.Load(), site.decoys.Load())
	}
	if _, ok := site.rowState(rowTicked); !ok {
		t.Fatal("want the other ticked row to stay in the active cart")
	}
	if _, ok := site.rowState(rowUnticked); !ok {
		t.Fatal("want the unticked row to stay in the active cart")
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the order ASIN removed from the active cart")
	}
}

func TestCartSaveMovesEverySameASINRow(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 2, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := s.cartSave(ctx); err != nil {
		t.Fatal(err)
	}
	saved := site.savedASINs()
	if site.saves.Load() != 2 || len(saved) != 2 {
		t.Fatalf("want both same-ASIN rows saved, got %d saves for %v", site.saves.Load(), saved)
	}
	for _, asin := range saved {
		if asin != "B000ABC123" {
			t.Fatalf("want only the order ASIN saved, got %v", saved)
		}
	}
	if site.deletes.Load() != 0 {
		t.Fatalf("want no delete during save, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the first same-ASIN row removed from the active cart")
	}
	if _, ok := site.rowState(rowOursTwo); ok {
		t.Fatal("want the second same-ASIN row removed from the active cart")
	}
	if _, ok := site.rowState(rowTicked); !ok {
		t.Fatal("want the other ASIN row to stay in the active cart")
	}
}

func TestCartSaveFailureLeavesRows(t *testing.T) {
	site := &cartServer{brokenSave: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err := s.cartSave(ctx)
	if err == nil {
		t.Fatal("want an error when the order ASIN is still active after saving")
	}
	if !errors.Is(err, errVerification) {
		t.Fatalf("want the reload to catch the unsaved order ASIN with errVerification, got %v", err)
	}
	if site.deletes.Load() != 0 {
		t.Fatalf("want no delete after a failed save, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowTicked); !ok {
		t.Fatal("want the other ticked row to stay after a failed save")
	}
	if _, ok := site.rowState(rowOurs); !ok {
		t.Fatal("want the order ASIN to stay after a failed save")
	}
}

func TestCartSaveWaitsForNavCounterDropOnTwoRows(t *testing.T) {
	site := &cartServer{laggingActive: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	if err := s.cartSave(ctx); err != nil {
		t.Fatalf("want both same-ASIN rows saved while the active count lags behind the nav count, got %v", err)
	}
	if site.saves.Load() != 2 {
		t.Fatalf("want two saves with the active count lagging, got %d", site.saves.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the first same-ASIN row saved before cartSave returned")
	}
	if _, ok := site.rowState(rowOursTwo); ok {
		t.Fatal("want the second same-ASIN row saved before cartSave returned")
	}
}

func TestCartSaveStopsWhenContextIsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	site := &cartServer{saveCancel: cancel, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	err := s.cartSave(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want cartSave to stop with context.Canceled when the context is canceled during save, got %v", err)
	}
	if site.loads.Load() != 1 {
		t.Fatalf("want no cart reload after the context was canceled, got %d loads", site.loads.Load())
	}
}

func TestCartSnapshotRejectsHiddenEmptyMarker(t *testing.T) {
	site := &cartServer{hiddenEmpty: true}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := s.page.Context(ctx).WaitLoad(); err != nil {
		t.Fatalf("want the cart page loaded before the snapshot, got %v", err)
	}
	pageCtx, pageCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer pageCancel()
	page, pageErr := s.page.Context(pageCtx).Eval("() => JSON.stringify({root: Boolean(document.querySelector('#sc-active-cart')), empty: document.querySelector('#sc-empty-cart')?.textContent ?? null, visible: Boolean(document.querySelector('#sc-empty-cart')?.checkVisibility())})")
	if pageErr != nil {
		t.Fatalf("want the cart page readable before the snapshot, got %v", pageErr)
	}
	state := struct {
		Root    bool   `json:"root"`
		Empty   string `json:"empty"`
		Visible bool   `json:"visible"`
	}{}
	if err := json.Unmarshal([]byte(page.Value.Str()), &state); err != nil {
		t.Fatalf("want the cart page state readable before the snapshot, got %v", err)
	}
	if !state.Root || state.Empty != "Empty" || state.Visible {
		t.Fatalf("want the cart page loaded with the hidden empty marker present and not visible, got %+v", state)
	}
	rows, err := s.cartSnapshot(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want the snapshot to wait with a deadline error while only a hidden empty marker is present, got rows %v and error %v", rows, err)
	}
}

func TestCartRestoreAfterFailedSelect(t *testing.T) {
	site := &cartServer{failTick: rowOurs, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	remembered, err := s.cartSelect(ctx, rowOurs)
	if err == nil {
		t.Fatal("want cartSelect to fail when ticking our row is rejected")
	}
	if !slices.Equal(remembered, []string{rowTicked}) {
		t.Fatalf("want cartSelect to return the remembered row %s on failure, got %v", rowTicked, remembered)
	}
	if site.ticks.Load() != 2 {
		t.Fatalf("want both the other row and our row clicked before the select failed, got %d ticks", site.ticks.Load())
	}
	if row, ok := site.rowState(rowTicked); !ok || row.selected {
		t.Fatalf("want the failed select to have unticked the other row, got row %+v present %v", row, ok)
	}
	restoreCtx, restoreCancel := context.WithTimeout(ctx, 20*time.Second)
	defer restoreCancel()
	if err := s.cartRestore(restoreCtx, remembered); err != nil {
		t.Fatalf("want restore to succeed after a failed select left stale tick state, got %v", err)
	}
	if row, ok := site.rowState(rowTicked); !ok || !row.selected {
		t.Fatalf("want restore to tick the remembered row again, got row %+v present %v", row, ok)
	}
	if row, ok := site.rowState(rowOurs); !ok || row.selected {
		t.Fatalf("want our row left unticked after restore, got row %+v present %v", row, ok)
	}
}

func TestCartSaveReloadsWithoutOrderASIN(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.cartSave(ctx); err != nil {
		t.Fatal(err)
	}
	if site.loads.Load() != 2 {
		t.Fatalf("want cartSave to reload and verify even without an order ASIN row, got %d loads", site.loads.Load())
	}
	if site.saves.Load() != 0 || site.ticks.Load() != 0 {
		t.Fatalf("want no save or tick without an order ASIN row, got %d saves and %d ticks",
			site.saves.Load(), site.ticks.Load())
	}
}

func TestCartSelectAndRestoreTickState(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	remembered, err := s.cartSelect(ctx, rowOurs)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(remembered, []string{rowTicked}) {
		t.Fatalf("want cartSelect to return the remembered row %s, got %v", rowTicked, remembered)
	}
	if site.ticks.Load() != 2 {
		t.Fatalf("want one click per row that changes ticked state, got %d clicks", site.ticks.Load())
	}
	if site.decoys.Load() != 0 {
		t.Fatalf("want no decoy checkbox clicked during select, got %d", site.decoys.Load())
	}
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		wantTicked := row.ID == rowOurs
		if row.Ticked != wantTicked {
			t.Fatalf("want only %s ticked after select, got %+v", rowOurs, rows)
		}
	}
	if site.deletes.Load() != 0 {
		t.Fatalf("want no delete during select, got %d", site.deletes.Load())
	}
	if err := s.cartRestore(ctx, remembered); err != nil {
		t.Fatal(err)
	}
	rows, err = s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		wantTicked := row.ID != rowUnticked
		if row.Ticked != wantTicked {
			t.Fatalf("want the remembered row ticked, the unticked row unticked and no unticking by restore, got %+v", rows)
		}
	}
	if site.deletes.Load() != 0 || site.decoys.Load() != 0 {
		t.Fatalf("want no delete or decoy click during restore, got %d deletes and %d decoy clicks",
			site.deletes.Load(), site.decoys.Load())
	}
}

func TestCartSelectIgnoresHiddenCheckbox(t *testing.T) {
	site := &cartServer{hiddenCheck: true, rows: []cartFixtureRow{
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	if _, err := s.cartSelect(ctx, rowOurs); err != nil {
		t.Fatalf("want cartSelect to use the checkbox in the visible label when a hidden checkbox is also present, got %v", err)
	}
	if site.decoys.Load() != 0 {
		t.Fatalf("want no hidden checkbox clicked during select, got %d", site.decoys.Load())
	}
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Ticked != (row.ID == rowOurs) {
			t.Fatalf("want only %s ticked after select, got %+v", rowOurs, rows)
		}
	}
}

func TestCartSelectRejectsOurQuantityTwo(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 2, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := s.cartSelect(ctx, rowOursTwo); !errors.Is(err, errVerification) {
		t.Fatalf("want errVerification when our row carries two units, got %v", err)
	}
	if site.loads.Load() != 2 {
		t.Fatalf("want the cart reloaded once to reach cartSelected, got %d loads", site.loads.Load())
	}
}

func TestCartRestoreIgnoresVanishedRow(t *testing.T) {
	site := &cartServer{
		rows: []cartFixtureRow{
			{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: false},
			{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	remembered := []string{"ROWGONE000000000000000000000000004", rowTicked}
	if err := s.cartRestore(ctx, remembered); err != nil {
		t.Fatalf("want restore to ignore a vanished row, got %v", err)
	}
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		wantTicked := row.ID == rowTicked
		if row.Ticked != wantTicked {
			t.Fatalf("want only the surviving remembered row ticked, got %+v", rows)
		}
	}
	if site.deletes.Load() != 0 || site.decoys.Load() != 0 {
		t.Fatalf("want no delete or decoy click during restore, got %d deletes and %d decoy clicks",
			site.deletes.Load(), site.decoys.Load())
	}
}

func TestCartRestoreWaitsForLoad(t *testing.T) {
	site := &cartServer{delayedLoad: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.cartRestore(ctx, []string{rowTicked}); err != nil {
		t.Fatalf("want restore to wait for the cart to load and tick the remembered row, got %v", err)
	}
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		wantTicked := row.ID == rowTicked
		if row.Ticked != wantTicked {
			t.Fatalf("want only the remembered row ticked after restore, got %+v", rows)
		}
	}
}

func TestClearCartWaitsForDelete(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to wait for the delete and remove the order row, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete of the order row, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the order row removed from the active cart by clearCart")
	}
	requireTickState(t, site, rowTicked, true)
}

func TestClearCartWaitsForDeleteAfterRowLeavesDOM(t *testing.T) {
	site := &cartServer{detachDelete: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to wait for the delete response even after the row leaves the DOM, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete of the order row, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the order row removed from the active cart by clearCart")
	}
	requireTickState(t, site, rowTicked, true)
}

func TestClearCartWaitsForCartLoadBeforeDelete(t *testing.T) {
	site := &cartServer{delayedLoad: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to wait for the cart rows to load before clicking delete, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete of the order row after the delayed cart load, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the order row removed from the active cart by clearCart")
	}
	requireTickState(t, site, rowTicked, true)
}

func TestClearCartWithoutOrderRowDoesNotDelete(t *testing.T) {
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to succeed when the order ASIN has no active row, got %v", err)
	}
	if site.deletes.Load() != 0 {
		t.Fatalf("want no delete when the order ASIN has no active row, got %d", site.deletes.Load())
	}
	requireTickState(t, site, rowTicked, true)
}

func TestClearCartWaitsForLateDeleteButton(t *testing.T) {
	site := &cartServer{lateDelete: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to wait for the delete button and remove the order row, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete of the order row after the delete button appears, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the order row removed from the active cart by clearCart")
	}
	requireTickState(t, site, rowTicked, true)
}

func TestClearCartReportsRowStillActiveAfterDelete(t *testing.T) {
	site := &cartServer{brokenDelete: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err := s.clearCart(ctx)
	if err == nil {
		t.Fatal("want clearCart to fail when the order row stays in the active cart after the delete")
	}
	if !errors.Is(err, errVerification) || !strings.Contains(err.Error(), "still in the active cart") {
		t.Fatalf("want errVerification with a still in the active cart message when the order row stays, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete attempt of the order row, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); !ok {
		t.Fatal("want the order row still in the active cart when delete is broken")
	}
	requireTickState(t, site, rowTicked, true)
}
