package amazon

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestPlacedOrderIsFoundInHistory(t *testing.T) {
	t.Parallel()
	const asin, id = "B000ABC123", "701-7155266-5748240"
	old := listedOrder{"702-9305962-2778643", []string{asin}}
	for _, tc := range []struct {
		name    string
		history []listedOrder
		placed  []listedOrder
		want    string
	}{
		{"new order beside an older one for the same item", []listedOrder{old}, []listedOrder{{id, []string{asin}}}, id},
		{"first order on the account", nil, []listedOrder{{id, []string{asin}}}, id},
		{"unrelated new order is ignored", []listedOrder{old}, []listedOrder{{"702-1052755-8008262", []string{"B000OTHER1"}}, {id, []string{asin}}}, id},
		{"purchase split into two orders", nil, []listedOrder{{id, []string{asin}}, {"702-1052755-8008262", []string{asin}}}, ""},
		{"order holds something else too", nil, []listedOrder{{id, []string{asin, "B000OTHER1"}}}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			b := testBrowser(t)
			b.limits.step = 3 * time.Second
			site := newCartSite()
			site.hideNumber, site.history, site.placed = true, tc.history, tc.placed
			useOrigin(t, b, site)
			ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
			defer cancel()
			lines := singleLine(asin)
			got, err := b.Place(ctx, Pair{"Alex 32 Main", "Visa 1234"}, lines, confirmedQuote(lines, fixtureTotalCents))
			if got != tc.want || (tc.want == "") != errors.Is(err, errPlacedUnidentified) {
				t.Fatalf("got %q, %v", got, err)
			}
			if site.submits.Load() != 1 {
				t.Fatalf("submitted %d times", site.submits.Load())
			}
		})
	}
}

func TestNewOrderNotListedYet(t *testing.T) {
	lines := []Line{{Item: Item{ASIN: "B000ABC123"}, Quantity: 1}, {Item: Item{ASIN: "B000DEF456"}, Quantity: 1}}
	earlier := map[string]bool{"702-9305962-2778643": true}
	if id, err := newOrder([]listedOrder{{"702-9305962-2778643", []string{"B000ABC123", "B000DEF456"}}}, earlier, lines); id != "" || err != nil {
		t.Fatalf("took an earlier order: %q, %v", id, err)
	}
	if id, err := newOrder([]listedOrder{{"701-7155266-5748240", []string{"B000ABC123"}}}, earlier, lines); id != "" || err == nil {
		t.Fatalf("accepted part of a purchase: %q, %v", id, err)
	}
}

func TestUnreadableHistoryDoesNotStopPurchase(t *testing.T) {
	t.Parallel()
	lines := singleLine("B000ABC123")
	for _, hidden := range []bool{false, true} {
		b := testBrowser(t)
		b.limits.history = 500 * time.Millisecond
		site := newCartSite()
		site.brokenHistory, site.hideNumber = true, hidden
		useOrigin(t, b, site)
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		got, err := b.Place(ctx, Pair{"Alex 32 Main", "Visa 1234"}, lines, confirmedQuote(lines, fixtureTotalCents))
		cancel()
		if hidden && (got != "" || !errors.Is(err, errPlacedUnidentified)) || !hidden && (err != nil || got != "123-1234567-7654321") {
			t.Fatalf("number hidden %v: got %q, %v", hidden, got, err)
		}
		if site.submits.Load() != 1 {
			t.Fatalf("submitted %d times", site.submits.Load())
		}
	}
}
