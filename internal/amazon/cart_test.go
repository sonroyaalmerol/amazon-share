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
	cartDelayMS         = 200
	cartActiveLagMS     = 150
	cartFragmentDelayMS = 150
)

type cartFixtureRow struct {
	id       string
	asin     string
	quantity int
	selected bool
}

type cartSavedFixture struct {
	id       string
	asin     string
	quantity int
}

type cartServer struct {
	mu                   sync.Mutex
	rows                 []cartFixtureRow
	saved                []cartSavedFixture
	brokenSave           bool
	concurrentSavedASIN  string
	concurrentActiveASIN string
	brokenMoveBack       bool
	moveBackActiveASIN   string
	injectActiveASIN     string
	brokenMoveBackID     string
	staleMoveBack        bool
	moveBackSelected     bool
	movedRowIDs          int
	delayedLoad          bool
	bareEmpty            bool
	customEmpty          bool
	hiddenEmpty          bool
	liveEmpty            bool
	liveDelete           bool
	removedRows          bool
	hiddenCheck          bool
	laggingActive        bool
	detachDelete         bool
	brokenDelete         bool
	brokenDeleteID       string
	lateDelete           bool
	maxQuantity          int
	splitStepper         bool
	lagRowQuantity       bool
	brokenDecrement      bool
	hideRestAfterDelete  bool
	saveCancel           func()
	checkoutPath         string
	failTick             string
	biasedLoad           int32
	countBias            int
	subtotalBias         int
	deletes              atomic.Int32
	decrements           atomic.Int32
	saves                atomic.Int32
	moves                atomic.Int32
	ticks                atomic.Int32
	raises               atomic.Int32
	loads                atomic.Int32
	decoys               atomic.Int32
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
		incrementDisabled := ""
		if c.maxQuantity > 0 && row.quantity >= c.maxQuantity {
			incrementDisabled = " disabled"
		}
		removed := ""
		if c.removedRows {
			removed = ` data-removed="true"`
		}
		fmt.Fprintf(&rows, `<div class="sc-list-item" data-itemid="%s" data-asin="%s" data-quantity="%d" data-isselected="%s"%s>`+
			`<span class="a-switch"><input type="checkbox" class="a-switch-input" checked onclick="decoyClick(this)"></span>`+
			hiddenCheck+
			`<span class="sc-item-check-checkbox-selector"><label><input type="checkbox"%s style="opacity:0" onclick="tick(this,'%s')"></label></span>`+
			`<fieldset name="sc-quantity" data-steppervalue="%d">`+
			`<button type="button" data-a-selector="decrement" onclick="changeRow('%s',-1)">-</button>`+
			`<button type="button" data-a-selector="increment"%s onclick="changeRow('%s',1)">+</button>`+
			`</fieldset>`+
			`<form onsubmit="saveRow(event,'%s')"><input type="submit" name="submit.save-for-later.%d" value="Save for later"></form>`+
			`<form onsubmit="deleteRow(event,'%s')">`+
			`<input type="submit" name="submit.delete-active.%d" value="Delete"%s></form>`+
			`</div>`, row.id, row.asin, row.quantity, selected, removed, checked, row.id, row.quantity,
			row.id, incrementDisabled, row.id, row.id, index, row.id, index, deleteStyle)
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
		case c.liveEmpty:
			active = `<div id="sc-active-cart" data-cart-total-item-count="0"><div class="a-cardui-body a-scroller-none">` +
				`<h3 class="a-size-large a-spacing-top-base sc-your-amazon-cart-is-empty">Your Amazon Cart is empty</h3>` +
				`<div class="sc-empty-cart">Check your Saved for later items below or continue shopping.</div></div></div>`
		default:
			active = `<div id="sc-active-cart" data-cart-total-item-count="0"><div class="sc-empty-cart-header">Empty</div></div>`
		}
	}
	saved := `<div id="sc-saved-cart"></div>`
	if len(c.saved) > 0 {
		var block strings.Builder
		block.WriteString(`<div id="sc-saved-cart">`)
		for _, row := range c.saved {
			fmt.Fprintf(&block, `<div class="a-row sc-list-item" data-itemtype="saved" data-itemid="%s" data-asin="%s" data-quantity="%d">`+
				`<div class="sc-other-action-links" style="display:none"><input type="submit" name="submit.move-to-cart.%s" data-action="move-to-cart" value="Move to cart"></div>`+
				`<form onsubmit="moveBack(event,'%s')"><input type="submit" name="submit.move-to-cart.%s" data-action="move-to-cart" value="Move to cart"></form>`+
				`</div>`, row.id, row.asin, row.quantity, row.id, row.id, row.id)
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
function moveBack(event, id) {
  event.preventDefault()
  delayed('/move-back?id=' + encodeURIComponent(id), function(body) {
    const state = JSON.parse(body)
    document.getElementById('nav-cart-count').textContent = String(state.total)
    document.querySelector('#sc-active-cart').dataset.cartTotalItemCount = String(state.total)
    setLabel(state.selected)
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
  const still = document.querySelectorAll('#sc-active-cart .sc-list-item[data-removed="true"]')
  const totalRows = document.querySelectorAll('#sc-active-cart .sc-list-item').length
  if (!` + fmt.Sprint(c.liveDelete) + ` && totalRows === still.length && !document.querySelector('#sc-active-cart .sc-empty-cart-header')) {
    const header = document.createElement('div')
    header.className = 'sc-empty-cart-header'
    header.textContent = 'Empty'
    document.getElementById('sc-active-cart').appendChild(header)
  }
  delayed('/delete?id=' + encodeURIComponent(id), function(body) {
    const state = JSON.parse(body)
    document.getElementById('nav-cart-count').textContent = String(state.total)
    if (!` + fmt.Sprint(c.liveDelete) + `) {
      document.querySelector('#sc-active-cart').dataset.cartTotalItemCount = String(state.total)
    }
    setLabel(state.selected)
    if (` + fmt.Sprint(c.hideRestAfterDelete) + `) {
      document.querySelectorAll('#sc-active-cart .sc-list-item').forEach(function(other) { other.style.display = 'none' })
      if (!document.querySelector('#sc-active-cart .sc-empty-cart-header')) {
        const header = document.createElement('div')
        header.className = 'sc-empty-cart-header'
        header.textContent = 'Empty'
        document.getElementById('sc-active-cart').appendChild(header)
      }
    }
  })
}
function changeRow(id, delta) {
  const x = new XMLHttpRequest()
  x.open('POST', '/change?id=' + encodeURIComponent(id) + '&delta=' + delta, true)
  x.onload = function() {
    if (x.responseText === 'gone' || x.responseText === 'fail') {
      if (x.responseText === 'gone') {
        const row = document.querySelector('#sc-active-cart [data-itemid="' + id + '"]')
        if (row) { row.dataset.removed = 'true'; row.style.display = 'none' }
      }
      return
    }
    setRowState(JSON.parse(x.responseText), id)
  }
  x.send()
}
function setRowState(state, id) {
  const row = document.querySelector('#sc-active-cart [data-itemid="' + id + '"]')
  if (row && state.quantity) {
    const field = row.querySelector('fieldset[name="sc-quantity"][data-steppervalue]')
    if (field) field.dataset.steppervalue = String(state.quantity)
    if (` + fmt.Sprint(c.lagRowQuantity) + `) {
      setTimeout(function() { row.dataset.quantity = String(state.quantity) }, ` + fmt.Sprint(cartDelayMS) + `)
    } else {
      row.dataset.quantity = String(state.quantity)
    }
    const increment = row.querySelector('button[data-a-selector="increment"]')
    if (increment) increment.disabled = state.capped
    if (state.raised && ` + fmt.Sprint(c.splitStepper) + ` && field) {
      field.parentElement.appendChild(field.cloneNode(true))
    }
  }
  if (state.total !== undefined) {
    document.getElementById('nav-cart-count').textContent = String(state.total)
    document.querySelector('#sc-active-cart').dataset.cartTotalItemCount = String(state.total)
  }
  if (state.selected !== undefined) setLabel(state.selected)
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
			`<script>setTimeout(function(){fetch('/cart-fragment').then(function(r){return r.text()}).then(function(html){document.getElementById('cart-root').innerHTML=html})},` + fmt.Sprint(cartFragmentDelayMS) + `)</script></body></html>`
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
		c.mu.Lock()
		if c.injectActiveASIN != "" {
			c.rows = append(c.rows, cartFixtureRow{id: "ROWEXTRA00000000000000000000000001", asin: c.injectActiveASIN, quantity: 1, selected: false})
			c.injectActiveASIN = ""
		}
		c.mu.Unlock()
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
		id := r.URL.Query().Get("id")
		io.WriteString(w, c.dropRow(id, !c.brokenDelete && c.brokenDeleteID != id, false))
	case "/change":
		delta, _ := strconv.Atoi(r.URL.Query().Get("delta"))
		io.WriteString(w, c.changeRow(r.URL.Query().Get("id"), delta))
	case "/move-back":
		c.moves.Add(1)
		id := r.URL.Query().Get("id")
		broken := c.brokenMoveBack || (c.brokenMoveBackID != "" && c.brokenMoveBackID == id)
		io.WriteString(w, c.moveBackRow(id, !broken, c.staleMoveBack))
	}
}

func (c *cartServer) moveBackRow(id string, move bool, stale bool) string {
	total, selected := 0, 0
	c.mu.Lock()
	if stale && move {
		for _, saved := range c.saved {
			if saved.id == id {
				total += saved.quantity
				break
			}
		}
	}
	if move && !stale {
		for index, saved := range c.saved {
			if saved.id != id {
				continue
			}
			c.saved = append(c.saved[:index], c.saved[index+1:]...)
			c.movedRowIDs++
			activeID := fmt.Sprintf("ROWMOVED%032d", c.movedRowIDs)
			c.rows = append(c.rows, cartFixtureRow{id: activeID, asin: saved.asin, quantity: saved.quantity, selected: c.moveBackSelected})
			if c.concurrentActiveASIN != "" {
				c.injectActiveASIN = c.concurrentActiveASIN
			}
			break
		}
	}
	if move && !stale && c.moveBackActiveASIN != "" {
		c.rows = append(c.rows, cartFixtureRow{id: "ROWEXTRA00000000000000000000000001", asin: c.moveBackActiveASIN, quantity: 1, selected: false})
		c.moveBackActiveASIN = ""
	}
	for _, row := range c.rows {
		total += row.quantity
		if row.selected {
			selected += row.quantity
		}
	}
	c.mu.Unlock()
	state, _ := json.Marshal(map[string]int{"total": total, "selected": selected})
	return string(state)
}

type cartRowChange struct {
	Quantity int  `json:"quantity"`
	Capped   bool `json:"capped"`
	Raised   bool `json:"raised"`
	Total    int  `json:"total"`
	Selected int  `json:"selected"`
}

func (c *cartServer) changeRow(id string, delta int) string {
	if delta > 0 {
		c.raises.Add(1)
	}
	if delta < 0 {
		c.decrements.Add(1)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var state cartRowChange
	found := false
	for index := range c.rows {
		if c.rows[index].id != id {
			continue
		}
		found = true
		next := c.rows[index].quantity + delta
		if delta < 0 && next <= 0 {
			if !c.brokenDecrement {
				c.rows = append(c.rows[:index], c.rows[index+1:]...)
			}
			break
		}
		if delta > 0 && c.maxQuantity > 0 && next > c.maxQuantity {
			next = c.rows[index].quantity
		}
		if delta < 0 && c.brokenDecrement {
			next = c.rows[index].quantity
		}
		c.rows[index].quantity = next
		state.Quantity = next
		state.Capped = c.maxQuantity > 0 && next >= c.maxQuantity
		state.Raised = delta > 0
		break
	}
	if !found && delta < 0 {
		return "gone"
	}
	for _, row := range c.rows {
		state.Total += row.quantity
		if row.selected {
			state.Selected += row.quantity
		}
	}
	value, _ := json.Marshal(state)
	return string(value)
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
				c.saved = append(c.saved, cartSavedFixture{id: "SAVED" + c.rows[index].id, asin: c.rows[index].asin, quantity: c.rows[index].quantity})
				if c.concurrentSavedASIN != "" {
					c.saved = append(c.saved, cartSavedFixture{id: "SAVEDEXTRA" + c.rows[index].id, asin: c.concurrentSavedASIN, quantity: 1})
				}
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
	var asins []string
	for _, row := range c.saved {
		asins = append(asins, row.asin)
	}
	return asins
}

func (c *cartServer) savedIDs() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var ids []string
	for _, row := range c.saved {
		ids = append(ids, row.id)
	}
	return ids
}

func (c *cartServer) savedRows() []cartSavedFixture {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]cartSavedFixture(nil), c.saved...)
}

func (c *cartServer) rowsForASIN(asin string) []cartFixtureRow {
	c.mu.Lock()
	defer c.mu.Unlock()
	var rows []cartFixtureRow
	for _, row := range c.rows {
		if row.asin == asin {
			rows = append(rows, row)
		}
	}
	return rows
}

func cartSession(t *testing.T, site *cartServer) (session, func()) {
	t.Helper()
	return cartSessionServe(t, site)
}

func cartSessionServe(t *testing.T, handler http.Handler) (session, func()) {
	t.Helper()
	b := testBrowser(t)
	b.limits.step = 5 * time.Second
	b.limits.poll = 50 * time.Millisecond
	server := httptest.NewServer(handler)
	b.origin = server.URL
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	p, err := b.client.Context(ctx).Page(proto.TargetCreateTarget{URL: b.origin + cartPath})
	if err != nil {
		cancel()
		server.Close()
		t.Fatal(err)
	}
	s := session{page: p, browser: b, lines: []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}}
	return s, func() {
		cancel()
		s.close()
		server.Close()
	}
}

const (
	rowOurs     = "ROWOURS0000000000000000000000000001"
	rowTicked   = "ROWTICKED00000000000000000000000002"
	rowUnticked = "ROWUNTICKED000000000000000000000003"
	rowOursTwo  = "ROWOURSTWO000000000000000000000004"
)

func owned(asin, id string, units int) []ownedRow {
	return []ownedRow{{cartRowRef: cartRowRef{id}, ASIN: asin, Units: units}}
}

func TestCartSnapshotReadsEmptyCart(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

func TestCartSnapshotReadsLiveEmptyCart(t *testing.T) {
	t.Parallel()
	site := &cartServer{liveEmpty: true, saved: []cartSavedFixture{{id: "SAVEDROW00000000000000000000000001", asin: "B000ABC123", quantity: 1}}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	rows, err := s.cartSnapshot(ctx)
	if err != nil {
		t.Fatalf("want the live empty cart page recognized without waiting, got %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("want no active rows on the live empty cart page, got %v", rows)
	}
	saved, err := s.cartSavedSnapshot(ctx)
	if err != nil {
		t.Fatalf("want the live saved rows readable beside the empty message, got %v", err)
	}
	if len(saved) != 1 || saved[0].ID != "SAVEDROW00000000000000000000000001" {
		t.Fatalf("want the saved row read from the live empty page, got %v", saved)
	}
}

func TestCartSnapshotRejectsRemovedRowsBeforeCountDrop(t *testing.T) {
	t.Parallel()
	site := &cartServer{removedRows: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	if err := s.page.Context(ctx).WaitLoad(); err != nil {
		t.Fatalf("want the cart page loaded before the snapshot, got %v", err)
	}
	rows, err := s.cartSnapshot(ctx)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("want the snapshot to wait while removed rows still show a stale cart count, got rows %v and error %v", rows, err)
	}
}

func TestCartSnapshotRejectsUnrenderedRows(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	site := &cartServer{biasedLoad: 1, subtotalBias: -1, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s.owned = owned("B000ABC123", rowOurs, 1)
	if _, err := s.cartSelect(ctx); !errors.Is(err, errVerification) {
		t.Fatalf("want cartSelected to reject the wrong subtotal with errVerification, got %v", err)
	}
	if site.loads.Load() != 2 {
		t.Fatalf("want the cart reloaded once to reach cartSelected, got %d loads", site.loads.Load())
	}
}

func TestCartSnapshotReadsActiveRows(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowUnticked, asin: "B000OTHER02", quantity: 2, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if _, err := s.cartSave(ctx); err != nil {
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
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 2, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	remembered, err := s.cartSave(ctx)
	if err != nil {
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
	if len(remembered.rows) != 2 || remembered.rows[0].SavedID != "SAVED"+rowOurs || remembered.rows[1].SavedID != "SAVED"+rowOursTwo {
		t.Fatalf("want both new saved row ids remembered in order, got %+v", remembered)
	}
	if !remembered.rows[0].Ticked || remembered.rows[0].Quantity != 1 || remembered.rows[1].Ticked || remembered.rows[1].Quantity != 2 {
		t.Fatalf("want each saved row to remember its tick and quantity, got %+v", remembered)
	}
	if !slices.Equal(remembered.original, []string{rowOurs, rowOursTwo}) {
		t.Fatalf("want the original active row ids remembered as %v, got %v", []string{rowOurs, rowOursTwo}, remembered.original)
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

func TestCartMoveBackRestoresQuantityAndTick(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		rows: []cartFixtureRow{
			{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
			{id: rowOursTwo, asin: "B000ABC123", quantity: 2, selected: false},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	remembered, err := s.cartSave(ctx)
	if err != nil {
		t.Fatal(err)
	}
	_, moveErr := s.cartMoveBack(ctx, remembered)
	if moveErr != nil {
		t.Fatalf("want the saved rows moved back, got %v", moveErr)
	}
	restored := site.rowsForASIN("B000ABC123")
	if len(restored) != 2 {
		t.Fatalf("want both saved rows back in the active cart, got %+v", restored)
	}
	want := map[int]bool{1: true, 2: false}
	for _, row := range restored {
		ticked, ok := want[row.quantity]
		if !ok || row.selected != ticked {
			t.Fatalf("want the quantity 1 row ticked and the quantity 2 row unticked, got %+v", restored)
		}
		delete(want, row.quantity)
	}
	if len(want) != 0 {
		t.Fatalf("want the rows back with their original quantities, got %+v", restored)
	}
	if len(site.savedASINs()) != 0 {
		t.Fatalf("want no saved rows left after moving both back, got %v", site.savedASINs())
	}
	requireTickState(t, site, rowTicked, true)
}

func TestCartMoveBackRestoresTicksOnNewRowID(t *testing.T) {
	t.Parallel()
	site := &cartServer{saved: []cartSavedFixture{
		{id: "ROWSVED01", asin: "B000ABC123", quantity: 2},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	kept, moveErr := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 2, Ticked: true, SavedID: "ROWSVED01"}}})
	if moveErr != nil || len(kept) != 0 {
		t.Fatalf("want the saved row moved back without any kept row, got kept %v error %v", kept, moveErr)
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 1 || rows[0].quantity != 2 || !rows[0].selected {
		t.Fatalf("want one ticked row of quantity 2 back in the active cart, got %+v", rows)
	}
	if site.moves.Load() != 1 {
		t.Fatalf("want one move back click, got %d", site.moves.Load())
	}
}

func TestCartMoveBackRestoresUntickOnNewRowID(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		moveBackSelected: true,
		saved: []cartSavedFixture{
			{id: "ROWSVED01", asin: "B000ABC123", quantity: 2},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	kept, moveErr := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 2, Ticked: false, SavedID: "ROWSVED01"}}})
	if moveErr != nil || len(kept) != 0 {
		t.Fatalf("want the ticked saved row moved back without any kept row, got kept %v error %v", kept, moveErr)
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 1 || rows[0].quantity != 2 || rows[0].selected {
		t.Fatalf("want one unticked row of quantity 2 back in the active cart, got %+v", rows)
	}
}

func TestCartMoveBackTriesEverySavedRow(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		brokenMoveBackID: "ROWSVED01",
		saved: []cartSavedFixture{
			{id: "ROWSVED01", asin: "B000OTHER01", quantity: 1},
			{id: "ROWSVED02", asin: "B000ABC123", quantity: 1},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	_, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{
		{ASIN: "B000OTHER01", Quantity: 1, Ticked: true, SavedID: "ROWSVED01"},
		{ASIN: "B000ABC123", Quantity: 1, Ticked: true, SavedID: "ROWSVED02"},
	}})
	if err == nil {
		t.Fatal("want an error when the first saved row cannot be moved back")
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 1 || !rows[0].selected {
		t.Fatalf("want the later saved row still moved back and ticked after the first failure, got %+v", rows)
	}
	if ids := site.savedIDs(); len(ids) != 1 || ids[0] != "ROWSVED01" {
		t.Fatalf("want only the failed saved row left in Save for later, got %v", ids)
	}
	var unrestored *unrestoredRows
	if !errors.As(err, &unrestored) || !slices.Equal(unrestored.ASINs, []string{"B000OTHER01"}) {
		t.Fatalf("want unrestoredRows naming only B000OTHER01, got %v", err)
	}
}

func TestCartMoveBackClearsStaleTickStateAfterFailedSelect(t *testing.T) {
	t.Parallel()
	site := &cartServer{failTick: rowOurs, saved: []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 1}}, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000OTHER02", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	s.owned = owned("B000OTHER02", rowOurs, 1)
	if _, err := s.cartSelect(ctx); err == nil {
		t.Fatal("want cartSelect to fail when ticking our row is rejected")
	}
	kept, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 1, Ticked: true, SavedID: "ROWSVED01"}}})
	if err != nil || len(kept) != 0 {
		t.Fatalf("want the move back to succeed after clearing stale tick state, got kept %v error %v", kept, err)
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 1 || !rows[0].selected {
		t.Fatalf("want the saved row moved back and ticked, got %+v", rows)
	}
}

func TestCartSaveIgnoresExistingSavedSameASINRows(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		rows:  []cartFixtureRow{{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true}},
		saved: []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 1}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	remembered, err := s.cartSave(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(remembered.rows) != 1 || remembered.rows[0].SavedID != "SAVED"+rowOurs {
		t.Fatalf("want only the newly saved row id remembered, got %+v", remembered)
	}
	if ids := site.savedIDs(); len(ids) != 2 || !slices.Contains(ids, "ROWSVED01") || !slices.Contains(ids, "SAVED"+rowOurs) {
		t.Fatalf("want the existing saved row kept beside the new one, got %v", ids)
	}
}

func TestCartMoveBackLeavesOtherSameASINSavedRows(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		saved: []cartSavedFixture{
			{id: "ROWSVED01", asin: "B000ABC123", quantity: 1},
			{id: "ROWSVED02", asin: "B000ABC123", quantity: 1},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 1, Ticked: true, SavedID: "ROWSVED02"}}}); err != nil {
		t.Fatalf("want only the remembered saved row moved back, got %v", err)
	}
	remaining := site.savedIDs()
	if len(remaining) != 1 || remaining[0] != "ROWSVED01" {
		t.Fatalf("want the other saved row with the same ASIN left in Save for later, got %v", remaining)
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 1 || rows[0].quantity != 1 || !rows[0].selected {
		t.Fatalf("want the remembered saved row back ticked, got %+v", rows)
	}
}

func TestCartMoveBackKeepsSavedRowWhenOwnRowStillActive(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		rows:  []cartFixtureRow{{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true}},
		saved: []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 2}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	kept, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 2, Ticked: false, SavedID: "ROWSVED01"}}})
	if err != nil {
		t.Fatalf("want the kept saved row reported without a move back failure, got %v", err)
	}
	if len(kept) != 1 || kept[0] != "B000ABC123" {
		t.Fatalf("want the saved ASIN reported as kept, got %v", kept)
	}
	if site.moves.Load() != 0 {
		t.Fatalf("want no move back while our row is still active, got %d moves", site.moves.Load())
	}
	remaining := site.savedIDs()
	if len(remaining) != 1 || remaining[0] != "ROWSVED01" {
		t.Fatalf("want the saved row left in Save for later, got %v", remaining)
	}
}

func TestCartMoveBackReportsFailure(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		brokenMoveBack: true,
		saved:          []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 1}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.browser.limits.moveBack = 2 * time.Second
	started := time.Now()
	err := s.restoreCart(t.Context(), nil, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 1, Ticked: true, SavedID: "ROWSVED01"}}}, nil)
	if elapsed := time.Since(started); elapsed > 4*time.Second {
		t.Fatalf("want the move back cut at its 2s limit, well before the 5s step limit, took %v", elapsed)
	}
	if site.moves.Load() != 1 {
		t.Fatalf("want one move back click before the limit cut the wait, got %d", site.moves.Load())
	}
	var unrestored *unrestoredRows
	if !errors.As(err, &unrestored) || !slices.Equal(unrestored.ASINs, []string{"B000ABC123"}) {
		t.Fatalf("want unrestoredRows naming the failed saved ASIN B000ABC123, got %v", err)
	}
	if len(site.rowsForASIN("B000ABC123")) != 0 {
		t.Fatalf("want no active row of the moved ASIN when the move back fails, got %+v", site.rowsForASIN("B000ABC123"))
	}
	if ids := site.savedIDs(); len(ids) != 1 || ids[0] != "ROWSVED01" {
		t.Fatalf("want the saved row still in Save for later when the move back fails, got %v", ids)
	}
}

func TestCartMoveBackRejectsMissingRestoredRow(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		staleMoveBack: true,
		saved:         []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 1}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if _, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 1, Ticked: true, SavedID: "ROWSVED01"}}}); !errors.Is(err, errVerification) {
		t.Fatalf("want errVerification when the cart counts settle without the saved row coming back, got %v", err)
	}
	if len(site.rowsForASIN("B000ABC123")) != 0 {
		t.Fatalf("want no active row of the moved ASIN when the move back adds none, got %+v", site.rowsForASIN("B000ABC123"))
	}
}

func TestCartSaveIgnoresConcurrentSavedRowOfOtherASIN(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		concurrentSavedASIN: "B000OTHER01",
		rows: []cartFixtureRow{
			{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
			{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	remembered, err := s.cartSave(ctx)
	if err != nil {
		t.Fatalf("want cartSave to ignore a concurrently saved row of another ASIN, got %v", err)
	}
	if len(remembered.rows) != 1 || remembered.rows[0].SavedID != "SAVED"+rowOurs {
		t.Fatalf("want only the order ASIN's saved row remembered, got %+v", remembered.rows)
	}
	if ids := site.savedIDs(); len(ids) != 2 || !slices.Contains(ids, "SAVED"+rowOurs) || !slices.Contains(ids, "SAVEDEXTRA"+rowOurs) {
		t.Fatalf("want both saved rows kept, got %v", ids)
	}
}

func TestCartSaveWrapsUnidentifiedSavedRowWithoutCancel(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		concurrentSavedASIN: "B000ABC123",
		rows:                []cartFixtureRow{{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	saved, err := s.cartSave(ctx)
	var unidentified *unidentifiedSavedRow
	if !errors.Is(err, errSavedUnidentified) || !errors.Is(err, errVerification) ||
		!errors.As(err, &unidentified) || unidentified.ASIN != "B000ABC123" {
		t.Fatalf("want errSavedUnidentified and errVerification naming ASIN B000ABC123 when the saved row cannot be identified after a successful save, got %v", err)
	}
	if len(saved.rows) != 0 {
		t.Fatalf("want no saved rows remembered when the save could not be identified, got %+v", saved.rows)
	}
	if len(site.savedASINs()) != 2 {
		t.Fatalf("want the save to have left both same-ASIN saved rows in Save for later, got %v", site.savedASINs())
	}
}

func TestCartSaveReportsUnidentifiedSavedRow(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	site := &cartServer{
		saveCancel:          cancel,
		concurrentSavedASIN: "B000ABC123",
		rows:                []cartFixtureRow{{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	saved, err := s.cartSave(ctx)
	var unidentified *unidentifiedSavedRow
	if !errors.Is(err, context.Canceled) || !errors.Is(err, errSavedUnidentified) || !errors.Is(err, errVerification) ||
		!errors.As(err, &unidentified) || unidentified.ASIN != "B000ABC123" {
		t.Fatalf("want context.Canceled, errSavedUnidentified and errVerification naming ASIN B000ABC123 when the saved row cannot be identified, got %v", err)
	}
	if len(saved.rows) != 0 {
		t.Fatalf("want no saved rows remembered when the save could not be identified, got %+v", saved.rows)
	}
}

func TestCartMoveBackIgnoresConcurrentActiveRowOfOtherASIN(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		concurrentActiveASIN: "B000OTHER01",
		saved:                []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 2}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	kept, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{{ASIN: "B000ABC123", Quantity: 2, Ticked: true, SavedID: "ROWSVED01"}}})
	if err != nil || len(kept) != 0 {
		t.Fatalf("want the saved row moved back despite a concurrent row of another ASIN, got kept %v error %v", kept, err)
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 1 || rows[0].quantity != 2 || !rows[0].selected {
		t.Fatalf("want one ticked row of quantity 2 back in the active cart, got %+v", rows)
	}
	if others := site.rowsForASIN("B000OTHER01"); len(others) != 1 || others[0].selected {
		t.Fatalf("want the concurrent other-ASIN row left unticked, got %+v", others)
	}
}

func TestCartMoveBackRestoresTickWhenCartChangesBeforeSettle(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		moveBackActiveASIN: "B000OTHER03",
		rows: []cartFixtureRow{
			{id: rowTicked, asin: "B000OTHER02", quantity: 1, selected: true},
			{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
			{id: rowOursTwo, asin: "B000ABC123", quantity: 2, selected: false},
		},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	saved, err := s.cartSave(ctx)
	if err != nil {
		t.Fatal(err)
	}
	kept, moveErr := s.cartMoveBack(ctx, saved)
	if moveErr != nil || len(kept) != 0 {
		t.Fatalf("want both saved rows moved back and ticked when another ASIN enters the cart before the move counts settle, got kept %v error %v", kept, moveErr)
	}
	restored := site.rowsForASIN("B000ABC123")
	if len(restored) != 2 {
		t.Fatalf("want both same-ASIN rows back in the active cart, got %+v", restored)
	}
	want := map[int]bool{1: true, 2: false}
	for _, row := range restored {
		ticked, ok := want[row.quantity]
		if !ok || row.selected != ticked {
			t.Fatalf("want the quantity 1 row ticked and the quantity 2 row unticked, got %+v", restored)
		}
		delete(want, row.quantity)
	}
	if len(want) != 0 {
		t.Fatalf("want the rows back with their original quantities, got %+v", restored)
	}
	if len(site.savedASINs()) != 0 {
		t.Fatalf("want no saved rows left after moving both back, got %v", site.savedASINs())
	}
	requireTickState(t, site, rowTicked, true)
}

func TestCartMoveBackWithoutSavedRowsLeavesCartAlone(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	loads := site.loads.Load()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := s.cartMoveBack(ctx, savedCart{}); err != nil {
		t.Fatalf("want no error when there is nothing saved to move back, got %v", err)
	}
	if site.loads.Load() != loads || site.ticks.Load() != 0 {
		t.Fatalf("want no cart reload or tick when nothing was saved, got %d loads and %d ticks", site.loads.Load()-loads, site.ticks.Load())
	}
}

func TestCartMoveBackSkipsOriginalActiveRowForKeptCheck(t *testing.T) {
	t.Parallel()
	site := &cartServer{
		rows:  []cartFixtureRow{{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false}},
		saved: []cartSavedFixture{{id: "ROWSVED01", asin: "B000ABC123", quantity: 2}},
	}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	kept, err := s.cartMoveBack(ctx, savedCart{
		rows:     []savedCartRow{{ASIN: "B000ABC123", Quantity: 2, Ticked: false, SavedID: "ROWSVED01"}},
		original: []string{rowOursTwo},
	})
	if err != nil || len(kept) != 0 {
		t.Fatalf("want the saved row moved back beside the original active row, got kept %v error %v", kept, err)
	}
	rows := site.rowsForASIN("B000ABC123")
	if len(rows) != 2 {
		t.Fatalf("want both the original row and the moved-back row active, got %+v", rows)
	}
}

func TestCartMoveBackNamesEveryUnrestoredASINAfterResetFailure(t *testing.T) {
	t.Parallel()
	site := &cartServer{saved: []cartSavedFixture{
		{id: "ROWSVED01", asin: "B000OTHER01", quantity: 1},
		{id: "ROWSVED02", asin: "B000ABC123", quantity: 1},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := s.cartMoveBack(ctx, savedCart{rows: []savedCartRow{
		{ASIN: "B000OTHER01", Quantity: 1, Ticked: true, SavedID: "ROWSVED01"},
		{ASIN: "B000ABC123", Quantity: 1, Ticked: true, SavedID: "ROWSVED02"},
	}})
	var unrestored *unrestoredRows
	if !errors.Is(err, context.Canceled) || !errors.As(err, &unrestored) ||
		!slices.Equal(unrestored.ASINs, []string{"B000OTHER01", "B000ABC123"}) {
		t.Fatalf("want context.Canceled and unrestoredRows naming both ASINs, got %v", err)
	}
}

func TestCartSaveFailureLeavesRows(t *testing.T) {
	t.Parallel()
	site := &cartServer{brokenSave: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	_, err := s.cartSave(ctx)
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
	t.Parallel()
	site := &cartServer{laggingActive: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	if _, err := s.cartSave(ctx); err != nil {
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
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	site := &cartServer{saveCancel: cancel, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	saved, err := s.cartSave(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("want cartSave to stop with context.Canceled when the context is canceled during save, got %v", err)
	}
	if len(saved.rows) != 1 || saved.rows[0].ASIN != "B000ABC123" || saved.rows[0].SavedID != "SAVED"+rowOurs {
		t.Fatalf("want the row saved before the cancel reported with its saved id so it can be moved back, got %+v", saved.rows)
	}
	if !slices.Equal(saved.original, []string{rowOurs, rowOursTwo}) {
		t.Fatalf("want both original same-ASIN row ids remembered so the still-active row is not treated as ours, got %v", saved.original)
	}
	if rows := site.rowsForASIN("B000ABC123"); len(rows) != 1 || rows[0].id != rowOursTwo {
		t.Fatalf("want the second same-ASIN row still active when the context is canceled, got %+v", rows)
	}
}

func TestCartSnapshotRejectsHiddenEmptyMarker(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
	site := &cartServer{failTick: rowOurs, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	s.owned = owned("B000ABC123", rowOurs, 1)
	remembered, err := s.cartSelect(ctx)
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
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if _, err := s.cartSave(ctx); err != nil {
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
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s.owned = owned("B000ABC123", rowOurs, 1)
	remembered, err := s.cartSelect(ctx)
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
	t.Parallel()
	site := &cartServer{hiddenCheck: true, rows: []cartFixtureRow{
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	defer cancel()
	s.owned = owned("B000ABC123", rowOurs, 1)
	if _, err := s.cartSelect(ctx); err != nil {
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

func TestCartSelectRejectsQuantityMismatch(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 3, selected: false},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	s.owned = owned("B000ABC123", rowOursTwo, 2)
	if _, err := s.cartSelect(ctx); !errors.Is(err, errVerification) {
		t.Fatalf("want errVerification when our row holds 3 units instead of the ordered 2, got %v", err)
	}
	if site.loads.Load() != 1 {
		t.Fatalf("want the cart select to reject the quantity before reloading, got %d loads", site.loads.Load())
	}
}

func TestCartRestoreIgnoresVanishedRow(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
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

func TestClearCartWaitsForDeleteOfLastRowWithoutEmptyMarker(t *testing.T) {
	t.Parallel()
	saved := []cartSavedFixture{
		{id: "ROWSVED01", asin: "B000OTHER01", quantity: 2},
		{id: "ROWSVED02", asin: "B000ABC123", quantity: 3},
	}
	site := &cartServer{liveDelete: true, saved: saved, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to finish after deleting the last active row when only saved rows remain, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete of the order row, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the order row removed from the active cart by clearCart")
	}
	if got := site.savedRows(); !slices.Equal(got, saved) {
		t.Fatalf("want the saved rows %+v left unchanged in id and quantity, got %+v", saved, got)
	}
}

func TestClearCartWaitsForDeleteAfterRowLeavesDOM(t *testing.T) {
	t.Parallel()
	site := &cartServer{detachDelete: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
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
	t.Parallel()
	site := &cartServer{delayedLoad: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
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
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to succeed when the order row has no active row, got %v", err)
	}
	if site.deletes.Load() != 0 {
		t.Fatalf("want no delete when the order ASIN has no active row, got %d", site.deletes.Load())
	}
	requireTickState(t, site, rowTicked, true)
}

func TestClearCartWaitsForLateDeleteButton(t *testing.T) {
	t.Parallel()
	site := &cartServer{lateDelete: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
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

func cartOwnedSession(t *testing.T, site *cartServer, lines []Line, rows []ownedRow) (session, func()) {
	t.Helper()
	s, cleanup := cartSession(t, site)
	s.lines = lines
	s.owned = rows
	return s, cleanup
}

func TestRaiseQuantityStopsAtStepperCap(t *testing.T) {
	t.Parallel()
	site := &cartServer{maxQuantity: 2, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 3}}
	s, cleanup := cartOwnedSession(t, site, lines, owned("B000ABC123", rowOurs, 1))
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.raiseQuantity(ctx, lines[0], 0); err == nil {
		t.Fatal("want raiseQuantity to fail when the cart caps the quantity below the ordered three")
	}
	if site.raises.Load() != 1 {
		t.Fatalf("want exactly one increment click before the cap is detected, got %d", site.raises.Load())
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 2 {
		t.Fatalf("want the cart row left at the cap of 2 units, got %+v", row)
	}
	if s.owned[0].Units != 2 || s.owned[0].Pending != 1 || s.owned[0].Base != 0 {
		t.Fatalf("want the failed click left pending above the two units ours, so cleanup removes both of our units, got %+v", s.owned[0])
	}
	cleanCtx, cleanCancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cleanCancel()
	if err := s.clearCart(cleanCtx); err != nil {
		t.Fatalf("want clearCart to remove both units after the failed raise, got %v", err)
	}
	if row, ok := site.rowState(rowOurs); ok {
		t.Fatalf("want the capped row of only our units deleted from the active cart, got %+v", row)
	}
}

func TestClearCartReportsLeftoverAfterFailedIncrement(t *testing.T) {
	t.Parallel()
	site := &cartServer{brokenDecrement: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 4, selected: false},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 3}},
		[]ownedRow{{cartRowRef: cartRowRef{rowOurs}, ASIN: "B000ABC123", Units: 1, Base: 2, Pending: 1}})
	defer cleanup()
	s.browser.limits.clear = 10 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cause := errors.New("raise failed")
	err := s.releaseCart(ctx, nil, savedCart{}, cause)
	if !errors.Is(err, errCartNotCleared) || !errors.Is(err, cause) {
		t.Fatalf("want errCartNotCleared joined with the raise error when the decrement does nothing, got %v", err)
	}
	if site.decrements.Load() != 1 {
		t.Fatalf("want one decrement attempt for the two units ours in the merged row, got %d", site.decrements.Load())
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 4 {
		t.Fatalf("want the cart row left at 4 units when the decrement does nothing, got %+v", row)
	}
}

func TestClearCartRemovesLandedPendingUnitFromMergedRow(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 5, selected: false},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 3}},
		[]ownedRow{{cartRowRef: cartRowRef{rowOurs}, ASIN: "B000ABC123", Units: 1, Base: 3, Pending: 1}})
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to remove both our unit and the pending unit that landed, got %v", err)
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 3 {
		t.Fatalf("want the three units of other members kept in the merged row, got %+v", row)
	}
}

func TestClearCartRefusesToGuessWhenPendingUnitsAreUnclear(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 3, selected: false},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 2}},
		[]ownedRow{{cartRowRef: cartRowRef{rowOurs}, ASIN: "B000ABC123", Units: 1, Pending: 1}})
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); !errors.Is(err, errVerification) {
		t.Fatalf("want errVerification when the row holds a quantity matching neither the landed nor the unlanded pending click, got %v", err)
	}
	if site.decrements.Load() != 0 {
		t.Fatalf("want no decrement when the number of our units is unclear, got %d", site.decrements.Load())
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 3 {
		t.Fatalf("want the row left at 3 units rather than guessing which units are ours, got %+v", row)
	}
}

func TestRaiseQuantityWaitsForDelayedRowQuantity(t *testing.T) {
	t.Parallel()
	site := &cartServer{lagRowQuantity: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 2}}
	s, cleanup := cartOwnedSession(t, site, lines, owned("B000ABC123", rowOurs, 1))
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.raiseQuantity(ctx, lines[0], 0); err != nil {
		t.Fatalf("want raiseQuantity to wait for the row quantity to catch up, got %v", err)
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 2 {
		t.Fatalf("want the cart row raised to 2 units, got %+v", row)
	}
}

func TestClearCartKeepsMergedUnitsWithDelayedRowQuantity(t *testing.T) {
	t.Parallel()
	site := &cartServer{lagRowQuantity: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: false},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}},
		owned("B000ABC123", rowOurs, 1))
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to wait for the row quantity and remove our unit, got %v", err)
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 1 {
		t.Fatalf("want the other unit kept in the merged row, got %+v", row)
	}
}

func TestRaiseQuantityFailsOnDuplicateStepper(t *testing.T) {
	t.Parallel()
	site := &cartServer{splitStepper: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 3}}
	s, cleanup := cartOwnedSession(t, site, lines, owned("B000ABC123", rowOurs, 1))
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.raiseQuantity(ctx, lines[0], 0); !errors.Is(err, errVerification) {
		t.Fatalf("want errVerification when the second stepper click finds two steppers, got %v", err)
	}
	if site.raises.Load() != 1 {
		t.Fatalf("want one increment click before the duplicate stepper is detected, got %d", site.raises.Load())
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 2 {
		t.Fatalf("want the row at 2 units after the landed click, got %+v", row)
	}
	if s.owned[0].Units != 1 || s.owned[0].Pending != 1 {
		t.Fatalf("want the landed click left pending above our one raised unit, got %+v", s.owned[0])
	}
	cleanCtx, cleanCancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cleanCancel()
	if err := s.clearCart(cleanCtx); err != nil {
		t.Fatalf("want clearCart to remove our units after the failed raise, got %v", err)
	}
	if row, ok := site.rowState(rowOurs); ok {
		t.Fatalf("want the row of only our units removed from the active cart, got %+v", row)
	}
}

func TestCartSelectTicksSeveralOwnedRowsOnly(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: false},
		{id: rowOursTwo, asin: "B000DEF456", quantity: 1, selected: false},
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
	}}
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 2},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 1},
	}
	rows := append(owned("B000ABC123", rowOurs, 2), owned("B000DEF456", rowOursTwo, 1)...)
	s, cleanup := cartOwnedSession(t, site, lines, rows)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	remembered, err := s.cartSelect(ctx)
	if err != nil {
		t.Fatalf("want cartSelect to tick both owned rows, got %v", err)
	}
	if !slices.Equal(remembered, []string{rowTicked}) {
		t.Fatalf("want the other member's ticked row remembered for restore, got %v", remembered)
	}
	requireTickState(t, site, rowOurs, true)
	requireTickState(t, site, rowOursTwo, true)
	requireTickState(t, site, rowTicked, false)
}

func TestClearCartKeepsExternalItemOfSameASIN(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: true},
		{id: rowUnticked, asin: "B000OTHER02", quantity: 1, selected: false},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}},
		owned("B000ABC123", rowOurs, 1))
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to decrement our unit out of a two-unit row, got %v", err)
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 1 {
		t.Fatalf("want our single unit removed and the existing unit kept in the same row, got %+v", row)
	}
	if _, ok := site.rowState(rowUnticked); !ok {
		t.Fatal("want the external cart row left untouched by clearCart")
	}
	if ticked := site.tickedRows(); len(ticked) != 1 || ticked[0].id != rowOurs {
		t.Fatalf("want the surviving unit still ticked, got %+v", ticked)
	}
}

func TestClearCartDeletesWholeMergedRow(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: true},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 2}},
		owned("B000ABC123", rowOurs, 2))
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to delete a row that holds only our units, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete of a row holding only our units, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the merged row gone from the active cart")
	}
}

func TestClearCartRemovesEveryOwnedRowWhenCartHidesRest(t *testing.T) {
	t.Parallel()
	site := &cartServer{hideRestAfterDelete: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: true},
		{id: rowOursTwo, asin: "B000DEF456", quantity: 1, selected: true},
	}}
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 2},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 1},
	}
	rows := append(owned("B000ABC123", rowOurs, 2), owned("B000DEF456", rowOursTwo, 1)...)
	s, cleanup := cartOwnedSession(t, site, lines, rows)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to remove both owned rows even when the cart hides the rest after the first delete, got %v", err)
	}
	if site.deletes.Load() != 2 {
		t.Fatalf("want one delete for each owned row, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the first owned row removed from the active cart")
	}
	if _, ok := site.rowState(rowOursTwo); ok {
		t.Fatal("want the second owned row removed from the active cart")
	}
}

func TestClearCartRemovesSecondRowWhenFirstDeleteFails(t *testing.T) {
	t.Parallel()
	site := &cartServer{brokenDeleteID: rowOurs, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000DEF456", quantity: 1, selected: true},
	}}
	rows := append(owned("B000ABC123", rowOurs, 1), owned("B000DEF456", rowOursTwo, 1)...)
	s, cleanup := cartOwnedSession(t, site, []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 1},
	}, rows)
	defer cleanup()
	s.browser.limits.clear = 40 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	err := s.releaseCart(ctx, nil, savedCart{}, errors.New("checkout failed"))
	var notCleared *cartNotCleared
	if !errors.Is(err, errCartNotCleared) || !errors.As(err, &notCleared) {
		t.Fatalf("want a cartNotCleared through releaseCart naming the row that stayed, got %v", err)
	}
	if !slices.Equal(notCleared.ASINs, []string{"B000ABC123"}) {
		t.Fatalf("want cartNotCleared ASINs [B000ABC123] naming only the row still in the cart, got %v", notCleared.ASINs)
	}
	var leftover *cartLeftover
	if !errors.As(err, &leftover) {
		t.Fatalf("want the cartLeftover cause kept through releaseCart, got %v", err)
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 1 {
		t.Fatalf("want the first row left in the cart at quantity 1 after its delete failed, got %+v present %v", row, ok)
	}
	if _, ok := site.rowState(rowOursTwo); ok {
		t.Fatal("want the second owned row removed after the first delete failed")
	}
}

func TestReleaseCartNamesEveryOwnedASINWhenCartIsUnreadable(t *testing.T) {
	t.Parallel()
	site := &cartServer{biasedLoad: 1, countBias: -1, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
		{id: rowOursTwo, asin: "B000DEF456", quantity: 1, selected: true},
	}}
	rows := append(owned("B000ABC123", rowOurs, 1), owned("B000DEF456", rowOursTwo, 1)...)
	s, cleanup := cartOwnedSession(t, site, []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 1},
	}, rows)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err := s.releaseCart(ctx, nil, savedCart{}, errors.New("checkout failed"))
	var notCleared *cartNotCleared
	if !errors.Is(err, errCartNotCleared) || !errors.As(err, &notCleared) {
		t.Fatalf("want cartNotCleared when the cart cannot be read during cleanup, got %v", err)
	}
	if !slices.Equal(notCleared.ASINs, []string{"B000ABC123", "B000DEF456"}) {
		t.Fatalf("want cartNotCleared naming every owned ASIN when the cart is unreadable, got %v", notCleared.ASINs)
	}
}

func TestReleaseCartReportsBothASINsWhenClaimedZeroRowAndFailingRowRemain(t *testing.T) {
	t.Parallel()
	site := &cartServer{brokenDeleteID: rowOursTwo, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 3, selected: false},
		{id: rowOursTwo, asin: "B000DEF456", quantity: 1, selected: true},
	}}
	rows := []ownedRow{
		{cartRowRef: cartRowRef{rowOurs}, ASIN: "B000ABC123", Units: 1, Pending: 1},
		{cartRowRef: cartRowRef{rowOursTwo}, ASIN: "B000DEF456", Units: 1},
	}
	s, cleanup := cartOwnedSession(t, site, []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 2},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 1},
	}, rows)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := s.releaseCart(ctx, nil, savedCart{}, errors.New("checkout failed"))
	var notCleared *cartNotCleared
	if !errors.Is(err, errCartNotCleared) || !errors.As(err, &notCleared) {
		t.Fatalf("want cartNotCleared when a row with zero claimed units stays beside a failing delete, got %v", err)
	}
	if !slices.Equal(notCleared.ASINs, []string{"B000ABC123", "B000DEF456"}) {
		t.Fatalf("want cartNotCleared naming both the untouched row and the row whose delete failed, got %v", notCleared.ASINs)
	}
	if _, ok := site.rowState(rowOurs); !ok {
		t.Fatal("want the row with zero claimed units left in the cart")
	}
	if _, ok := site.rowState(rowOursTwo); !ok {
		t.Fatal("want the row whose delete failed still in the cart")
	}
}

func TestReleaseCartNamesVanishedMergedRowAsCleared(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 3, selected: false},
	}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/change" {
			site.ServeHTTP(w, r)
			return
		}
		site.decrements.Add(1)
		site.edit(func(rows []cartFixtureRow) []cartFixtureRow {
			return slices.DeleteFunc(rows, func(row cartFixtureRow) bool { return row.id == rowOurs })
		})
		w.Header().Set("Content-Type", "text/html")
		io.WriteString(w, "gone")
	})
	s, cleanup := cartSessionServe(t, handler)
	defer cleanup()
	s.lines = []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}
	s.owned = owned("B000ABC123", rowOurs, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	cause := errors.New("checkout failed")
	err := s.releaseCart(ctx, nil, savedCart{}, cause)
	if !errors.Is(err, cause) || errors.Is(err, errCartNotCleared) {
		t.Fatalf("want only the original cause when the merged row vanished during cleanup, got %v", err)
	}
	if site.decrements.Load() != 1 {
		t.Fatalf("want one decrement click on the merged row, got %d", site.decrements.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the vanished merged row gone from the active cart")
	}
}

func TestReleaseCartIgnoresFailedDeleteWhenRereadShowsCartCleared(t *testing.T) {
	t.Parallel()
	site := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/delete" {
			site.ServeHTTP(w, r)
			return
		}
		rec := httptest.NewRecorder()
		site.ServeHTTP(rec, r)
		state := map[string]int{}
		if err := json.Unmarshal(rec.Body.Bytes(), &state); err != nil {
			t.Errorf("want the delete response readable, got %v", err)
			return
		}
		state["total"] = 7
		body, _ := json.Marshal(state)
		w.Header().Set("Content-Type", "text/html")
		w.Write(body)
	})
	s, cleanup := cartSessionServe(t, handler)
	defer cleanup()
	s.browser.limits.clear = 3 * time.Second
	s.lines = []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}}
	s.owned = owned("B000ABC123", rowOurs, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	cause := errors.New("checkout failed")
	started := time.Now()
	err := s.releaseCart(ctx, nil, savedCart{}, cause)
	if !errors.Is(err, cause) || errors.Is(err, errCartNotCleared) {
		t.Fatalf("want only the original cause when the row step failed but the re-read shows the cart clear, got %v", err)
	}
	if elapsed := time.Since(started); elapsed < s.browser.limits.clear {
		t.Fatalf("want the row step to use up the first clear budget of %v before the re-read, got %v", s.browser.limits.clear, elapsed)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want exactly one delete click, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); ok {
		t.Fatal("want the deleted row gone from the active cart")
	}
}

func addLineSite(cart *cartServer, onCartView func(w http.ResponseWriter)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case cartPath:
			if onCartView != nil {
				onCartView(w)
			}
			cart.ServeHTTP(w, r)
		case "/tick", "/save", "/delete", "/decoy", "/move-back", "/change":
			cart.ServeHTTP(w, r)
		case "/dp/B000ABC123":
			product, _, _ := strings.Cut(fixture, `<input type="button" name="proceedToRetailCheckout"`)
			io.WriteString(w, product)
		case "/cart":
			addOrderLine(cart, "B000ABC123")
			http.Redirect(w, r, cartPath, http.StatusSeeOther)
		default:
			http.NotFound(w, r)
		}
	})
}

func TestAddLineRecordsOwnershipWhenCartLoadFails(t *testing.T) {
	t.Parallel()
	cart := &cartServer{}
	var views atomic.Int32
	handler := addLineSite(cart, func(w http.ResponseWriter) {
		if _, ok := cart.rowState(rowAdded); ok && views.Add(1) == 2 {
			page := cart.render()
			io.WriteString(w, strings.Replace(page, `data-cart-total-item-count="1"`, `data-cart-total-item-count="9"`, 1))
		}
	})
	s, cleanup := cartSessionServe(t, handler)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := s.addLine(ctx, s.lines[0])
	if !errors.Is(err, errVerification) || errors.Is(err, errCartMayHold) {
		t.Fatalf("want errVerification from the failed cart load without errCartMayHold, got %v", err)
	}
	if len(s.owned) != 1 || s.owned[0].RowID != rowAdded || s.owned[0].ASIN != "B000ABC123" {
		t.Fatalf("want ownership of %s recorded after the failed cart load, got %+v", rowAdded, s.owned)
	}
	if err := s.clearCart(ctx); err != nil {
		t.Fatalf("want clearCart to remove the added row once ownership is recorded, got %v", err)
	}
	if _, ok := cart.rowState(rowAdded); ok {
		t.Fatal("want the added row removed from the active cart by clearCart")
	}
}

func TestAddLineRecordsOwnershipAfterCancelledCartLoad(t *testing.T) {
	t.Parallel()
	cart := &cartServer{}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var views atomic.Int32
	handler := addLineSite(cart, func(w http.ResponseWriter) {
		if _, ok := cart.rowState(rowAdded); ok && views.Add(1) == 2 {
			cancel()
		}
	})
	s, cleanup := cartSessionServe(t, handler)
	defer cleanup()
	err := s.addLine(ctx, s.lines[0])
	if !errors.Is(err, context.Canceled) || errors.Is(err, errCartMayHold) {
		t.Fatalf("want context.Canceled from the cancelled cart load without errCartMayHold, got %v", err)
	}
	if len(s.owned) != 1 || s.owned[0].RowID != rowAdded || s.owned[0].ASIN != "B000ABC123" {
		t.Fatalf("want ownership of %s recorded despite the cancelled caller context, got %+v", rowAdded, s.owned)
	}
	cleanCtx, cleanCancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cleanCancel()
	if err := s.clearCart(cleanCtx); err != nil {
		t.Fatalf("want clearCart to remove the added row after the cancelled checkout, got %v", err)
	}
	if _, ok := cart.rowState(rowAdded); ok {
		t.Fatal("want the added row removed from the active cart by clearCart")
	}
}

func TestAddLineReportsCartMayHoldWhenTwoRowsAppear(t *testing.T) {
	t.Parallel()
	cart := &cartServer{}
	var views atomic.Int32
	handler := addLineSite(cart, func(w http.ResponseWriter) {
		if views.Add(1) == 2 {
			cart.edit(func(rows []cartFixtureRow) []cartFixtureRow {
				return append(rows, cartFixtureRow{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false})
			})
		}
	})
	s, cleanup := cartSessionServe(t, handler)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := s.addLine(ctx, s.lines[0])
	var hold *cartMayHold
	if !errors.Is(err, errVerification) || !errors.Is(err, errCartMayHold) || !errors.As(err, &hold) || hold.ASIN != "B000ABC123" {
		t.Fatalf("want errVerification and errCartMayHold for ASIN B000ABC123 when two new rows of it appear, got %v", err)
	}
	if len(s.owned) != 0 {
		t.Fatalf("want no ownership recorded when two new cart lines match, got %+v", s.owned)
	}
}

func TestRecordAddedReportsUnreachableCart(t *testing.T) {
	t.Parallel()
	cart := &cartServer{rows: []cartFixtureRow{{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true}}}
	s, cleanup := cartSession(t, cart)
	defer cleanup()
	s.browser.origin = "http://127.0.0.1:1"
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := s.recordAdded(ctx, "B000ABC123", map[string]int{})
	var hold *cartMayHold
	if !errors.Is(err, errCartMayHold) || !errors.As(err, &hold) || hold.ASIN != "B000ABC123" {
		t.Fatalf("want errCartMayHold for ASIN B000ABC123 when the cart page cannot be loaded, got %v", err)
	}
	if len(s.owned) != 0 {
		t.Fatalf("want no ownership recorded when the cart page cannot be loaded, got %+v", s.owned)
	}
}

func TestRecordAddedReportsUnverifiedCart(t *testing.T) {
	t.Parallel()
	cart := &cartServer{biasedLoad: 1, countBias: -1, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, cart)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := s.recordAdded(ctx, "B000ABC123", map[string]int{})
	var hold *cartMayHold
	if !errors.Is(err, errCartMayHold) || !errors.Is(err, errVerification) || !errors.As(err, &hold) || hold.ASIN != "B000ABC123" {
		t.Fatalf("want errCartMayHold and errVerification for ASIN B000ABC123 when the cart snapshot fails, got %v", err)
	}
	if len(s.owned) != 0 {
		t.Fatalf("want no ownership recorded when the cart snapshot fails, got %+v", s.owned)
	}
}

func TestRecordAddedReportsAmbiguousAddedRow(t *testing.T) {
	t.Parallel()
	cart := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: false},
		{id: rowOursTwo, asin: "B000ABC123", quantity: 1, selected: false},
	}}
	s, cleanup := cartSession(t, cart)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := s.recordAdded(ctx, "B000ABC123", map[string]int{})
	var hold *cartMayHold
	if !errors.Is(err, errCartMayHold) || !errors.Is(err, errVerification) || !errors.As(err, &hold) || hold.ASIN != "B000ABC123" {
		t.Fatalf("want errCartMayHold and errVerification for ASIN B000ABC123 when two new cart lines match, got %v", err)
	}
	if len(s.owned) != 0 {
		t.Fatalf("want no ownership recorded when two new cart lines match, got %+v", s.owned)
	}
}

func TestRecordAddedRecordsMergedUnitAndReportsASIN(t *testing.T) {
	t.Parallel()
	cart := &cartServer{rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: false},
	}}
	s, cleanup := cartSession(t, cart)
	defer cleanup()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	err := s.recordAdded(ctx, "B000ABC123", map[string]int{rowOurs: 1})
	var merged *cartMerged
	if !errors.Is(err, errVerification) || errors.Is(err, errCartMayHold) || !errors.As(err, &merged) || merged.ASIN != "B000ABC123" {
		t.Fatalf("want errVerification with cartMerged naming B000ABC123 without errCartMayHold for the merged unit, got %v", err)
	}
	if len(s.owned) != 1 || s.owned[0].RowID != rowOurs || s.owned[0].Units != 1 {
		t.Fatalf("want the merged unit recorded against row %s, got %+v", rowOurs, s.owned)
	}
}

func TestClearCartReportsBrokenDecrement(t *testing.T) {
	t.Parallel()
	site := &cartServer{brokenDecrement: true, rows: []cartFixtureRow{
		{id: rowOurs, asin: "B000ABC123", quantity: 2, selected: true},
	}}
	s, cleanup := cartOwnedSession(t, site,
		[]Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}},
		owned("B000ABC123", rowOurs, 1))
	defer cleanup()
	s.browser.limits.clear = 30 * time.Second
	s.browser.limits.step = 4 * time.Second
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	err := s.clearCart(ctx)
	if !errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errVerification) {
		t.Fatalf("want the deadline error from the stuck decrement without errVerification, got %v", err)
	}
	var stuck *stepNotRun
	if !errors.As(err, &stuck) || stuck.step != "cartDecrement" {
		t.Fatalf("want the error to carry the stuck step cartDecrement, got %v", err)
	}
	if site.decrements.Load() != 1 {
		t.Fatalf("want exactly one decrement request for the merged row, got %d", site.decrements.Load())
	}
	row, ok := site.rowState(rowOurs)
	if !ok || row.quantity != 2 {
		t.Fatalf("want the row left at 2 units when the decrement does nothing, got %+v present %v", row, ok)
	}
}

func TestClearCartReportsRowStillActiveAfterDelete(t *testing.T) {
	t.Parallel()
	site := &cartServer{brokenDelete: true, rows: []cartFixtureRow{
		{id: rowTicked, asin: "B000OTHER01", quantity: 1, selected: true},
		{id: rowOurs, asin: "B000ABC123", quantity: 1, selected: true},
	}}
	s, cleanup := cartSession(t, site)
	defer cleanup()
	s.owned = owned("B000ABC123", rowOurs, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	err := s.clearCart(ctx)
	if err == nil {
		t.Fatal("want clearCart to fail when the order row stays in the active cart after the delete")
	}
	var leftover *cartLeftover
	if !errors.Is(err, errVerification) || !errors.As(err, &leftover) || !slices.Equal(leftover.ASINs, []string{"B000ABC123"}) {
		t.Fatalf("want errVerification with cartLeftover naming B000ABC123 when the order row stays, got %v", err)
	}
	if site.deletes.Load() != 1 {
		t.Fatalf("want one delete attempt of the order row, got %d", site.deletes.Load())
	}
	if _, ok := site.rowState(rowOurs); !ok {
		t.Fatal("want the order row still in the active cart when delete is broken")
	}
	requireTickState(t, site, rowTicked, true)
}

func TestCheckTicksOwnedBeforeSubmit(t *testing.T) {
	t.Parallel()
	orderRow := ownedRow{cartRowRef: cartRowRef{rowOurs}, ASIN: "B000ABC123", Units: 2}
	tests := []struct {
		name  string
		rows  []cartRow
		owned []ownedRow
		want  error
	}{
		{
			name:  "exact match",
			rows:  []cartRow{{ID: rowOurs, ASIN: "B000ABC123", Quantity: 2, Ticked: true}},
			owned: []ownedRow{orderRow},
			want:  nil,
		},
		{
			name:  "external ticked row",
			rows:  []cartRow{{ID: rowOurs, ASIN: "B000ABC123", Quantity: 2, Ticked: true}, {ID: rowTicked, ASIN: "B000OTHER01", Quantity: 1, Ticked: true}},
			owned: []ownedRow{orderRow},
			want:  errOutsideRowTicked,
		},
		{
			name:  "owned row not ticked",
			rows:  []cartRow{{ID: rowOurs, ASIN: "B000ABC123", Quantity: 2}},
			owned: []ownedRow{orderRow},
			want:  errOrderRowUnticked,
		},
		{
			name:  "owned row missing",
			rows:  []cartRow{{ID: rowTicked, ASIN: "B000OTHER01", Quantity: 1}},
			owned: []ownedRow{orderRow},
			want:  errOrderRowUnticked,
		},
		{
			name:  "owned row with another quantity",
			rows:  []cartRow{{ID: rowOurs, ASIN: "B000ABC123", Quantity: 3, Ticked: true}},
			owned: []ownedRow{orderRow},
			want:  errOrderRowQuantity,
		},
		{
			name:  "no rows",
			rows:  nil,
			owned: []ownedRow{orderRow},
			want:  errOrderRowUnticked,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			err := checkTicksOwned(test.rows, test.owned)
			if !errors.Is(err, test.want) {
				t.Fatalf("want %v, got %v", test.want, err)
			}
			if err != nil && !errors.Is(err, errVerification) {
				t.Fatalf("want the pre-submit tick error to wrap errVerification, got %v", err)
			}
		})
	}
}
