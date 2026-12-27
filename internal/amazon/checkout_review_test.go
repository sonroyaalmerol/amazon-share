package amazon

import (
	"errors"
	"strings"
	"testing"
)

func TestVerifyReview(t *testing.T) {
	const a, b, c = "B000ABC123", "B000DEF456", "B000GHI789"
	lines := []Line{{Item{ASIN: a}, 2}, {Item{ASIN: b}, 1}, {Item{ASIN: c}, 1}}
	free, fast := Option{"Friday", 0}, Option{"Tomorrow", 599}
	choices := []Choice{{[]string{b, a}, fast}}
	confirmed := Quote{TotalCents: 2000, ShippingCents: 599, Shipments: []Shipment{
		{ASINs: []string{c}},
		{ASINs: []string{b, a}, Options: []Option{free, fast}, Selected: fast},
	}}
	review := func() Quote {
		return Quote{TotalCents: 1900, ShippingCents: 400,
			Items: []CheckoutItem{{ASIN: b, Quantity: 1}, {ASIN: c, Quantity: 1}, {ASIN: a, Quantity: 2}},
			Shipments: []Shipment{
				{ASINs: []string{a, b}, Options: []Option{fast, free, {"Next week", 0}}, Selected: fast},
				{ASINs: []string{c}},
			},
		}
	}
	for _, previous := range []*Quote{nil, &confirmed} {
		if err := verifyReview(review(), lines, choices, previous); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("unchanged total", func(t *testing.T) {
		q := review()
		q.TotalCents = 2000
		if err := verifyReview(q, lines, choices, &confirmed); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("duplicate confirmed shipment", func(t *testing.T) {
		previous := confirmed
		previous.Shipments = []Shipment{confirmed.Shipments[0], confirmed.Shipments[0]}
		if err := verifyReview(review(), lines, nil, &previous); !errors.Is(err, errVerification) {
			t.Fatalf("expected verification error, got %v", err)
		}
	})
	for name, change := range map[string]func(*Quote){
		"zero total":                func(q *Quote) { q.TotalCents = 0 },
		"eight digit dollar total":  func(q *Quote) { q.TotalCents = 1_000_000_000 },
		"negative shipping":         func(q *Quote) { q.ShippingCents = -1 },
		"missing item":              func(q *Quote) { q.Items = q.Items[1:] },
		"duplicate item":            func(q *Quote) { q.Items[0] = q.Items[1] },
		"wrong quantity":            func(q *Quote) { q.Items[2].Quantity = 1 },
		"unknown item":              func(q *Quote) { q.Items[0].ASIN = "B000JKL012" },
		"missing shipment":          func(q *Quote) { q.Shipments = q.Shipments[:1] },
		"empty shipment":            func(q *Quote) { q.Shipments = append(q.Shipments, Shipment{}) },
		"unknown shipment":          func(q *Quote) { q.Shipments[1].ASINs[0] = "B000JKL012" },
		"overlap":                   func(q *Quote) { q.Shipments[1].ASINs = []string{b, c} },
		"duplicate ASIN":            func(q *Quote) { q.Shipments[0].ASINs = []string{a, b, a} },
		"unoffered selection":       func(q *Quote) { q.Shipments[0].Selected.PriceCents++ },
		"empty selection":           func(q *Quote) { q.Shipments[0].Selected = Option{} },
		"selection without options": func(q *Quote) { q.Shipments[1].Selected.PriceCents = 1 },
		"invalid option":            func(q *Quote) { q.Shipments[0].Options[1].PriceCents = -1 },
		"duplicate option":          func(q *Quote) { q.Shipments[0].Options[1] = fast },
	} {
		t.Run(name, func(t *testing.T) {
			q := review()
			change(&q)
			if err := verifyReview(q, lines, nil, nil); !errors.Is(err, errVerification) {
				t.Fatalf("expected verification error, got %v", err)
			}
		})
	}
	for name, requested := range map[string][]Choice{
		"offered but not selected":    {{[]string{a, b}, free}},
		"choice for partial shipment": {{[]string{a}, fast}},
		"duplicate choice":            {choices[0], choices[0]},
		"empty choice":                {{}},
		"unoffered choice":            {{[]string{a, b}, Option{"Private label", 0}}},
	} {
		t.Run(name, func(t *testing.T) {
			err := verifyReview(review(), lines, requested, nil)
			if !errors.Is(err, errVerification) || strings.Contains(err.Error(), "Private label") || strings.Contains(err.Error(), a) {
				t.Fatalf("expected redacted verification error, got %v", err)
			}
		})
	}
	for name, change := range map[string]func(*Quote){
		"higher total":          func(q *Quote) { q.TotalCents = 2001 },
		"changed selection":     func(q *Quote) { q.Shipments[0].Selected = free },
		"withdrawn alternative": func(q *Quote) { q.Shipments[0].Options = q.Shipments[0].Options[:1] },
		"repriced alternative":  func(q *Quote) { q.Shipments[0].Options[1].PriceCents++ },
		"regrouped items":       func(q *Quote) { q.Shipments[0].ASINs = []string{a, c}; q.Shipments[1].ASINs = []string{b} },
	} {
		t.Run(name, func(t *testing.T) {
			q := review()
			change(&q)
			if err := verifyReview(q, lines, nil, nil); err != nil {
				t.Fatal(err)
			}
			if err := verifyReview(q, lines, nil, &confirmed); !errors.Is(err, errVerification) {
				t.Fatalf("expected verification error, got %v", err)
			}
		})
	}
}

// Items shipping together with a subscription discount, as Amazon shows them.
func TestApproveItemsShippingTogether(t *testing.T) {
	asins := []string{"B000ABC123", "B000DEF456", "B000GHI789"}
	cents := func(n int) *int { return &n }
	var lines []Line
	q := Quote{TotalCents: 4837, Shipments: []Shipment{{
		ASINs:    asins,
		Options:  []Option{{"Fastest Tomorrow, Dec 27", 0}, {"Fewer trips Monday, Dec 28", 0}},
		Selected: Option{"Fewer trips Monday, Dec 28", 0},
	}}}
	for _, asin := range asins {
		lines = append(lines, Line{Item: Item{ASIN: asin}, Quantity: 1})
		q.Items = append(q.Items, CheckoutItem{ASIN: asin, Quantity: 1})
	}
	for _, row := range []struct {
		label  string
		amount int
	}{{"Items (3):", 4339}, {"Shipping & Handling:", 0}, {"Subscription saving:", -59}, {"Estimated GST/HST:", 557}, {"Estimated PST/RST/QST:", 0}, {"Order Total:", 4837}} {
		q.Breakdown = append(q.Breakdown, Charge{Label: row.label, AmountCents: cents(row.amount)})
	}
	review := checkoutReview{quote: q, snapshot: "review"}
	for _, confirmed := range []*Quote{nil, &q} {
		if _, err := review.approve(lines, nil, confirmed); err != nil {
			t.Fatal(err)
		}
	}
	q.Breakdown[2].AmountCents = cents(59)
	if _, err := review.approve(lines, nil, nil); err == nil {
		t.Fatal("accepted a subscription charge")
	}
}
