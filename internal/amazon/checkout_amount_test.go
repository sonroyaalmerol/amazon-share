package amazon

import (
	"errors"
	"testing"
)

func TestVerifyCharges(t *testing.T) {
	row := func(label string, cents int) Charge { return Charge{label, &cents} }
	shipment := func(label string, cents int) Shipment {
		option := Option{label, cents}
		return Shipment{Selected: option, Options: []Option{option}}
	}
	total := row("Order Total:", 1210)
	paid := row("Shipping & Handling:", 599)
	free := row("Free Shipping:", 0)
	discount := row("Free Shipping:", -200)
	rush := shipment("Tomorrow", 399)
	noRush := shipment("No-Rush Saturday", 0)
	reward := row("No-Rush Reward:", -80)
	promo := Charge{Label: "Promotion applied::"}
	for _, tc := range []struct {
		name      string
		shipping  int
		shipments []Shipment
		rows      []Charge
		valid     bool
	}{
		{"legacy", 599, []Shipment{{}}, nil, true},
		{"missing breakdown with options", 399, []Shipment{rush}, nil, false},
		{"all recognized rows", 399, []Shipment{rush, noRush}, []Charge{row("Items (3):", 1000), paid, discount, reward, promo, row("Subscription saving:", -50), row("Estimated Regulatory Fees:", 4), row("Estimated GST/HST:", 36), row("Estimated PST/RST/QST:", 25), row("Import Fees Deposit", 12), total}, true},
		{"two paid deliveries", 599, []Shipment{rush, shipment("Friday", 200)}, []Charge{paid, total}, true},
		{"partial shipping discount", 399, []Shipment{rush}, []Charge{paid, discount, total}, true},
		{"unknown shipping option", 599, []Shipment{rush, {}}, []Charge{paid, total}, true},
		{"discount without charge at zero", 0, []Shipment{{}}, []Charge{free, total}, true},
		{"negative promotion", 0, []Shipment{{}}, []Charge{free, row("Promotion applied::", -100), total}, true},
		{"free shipping cancels charge", 0, []Shipment{noRush}, []Charge{paid, row("Free Shipping:", -599), total}, true},
		{"charge absent", 0, nil, []Charge{total}, false},
		{"net shipping mismatch", 599, []Shipment{{}}, []Charge{paid, discount, total}, false},
		{"shipment sum mismatch", 599, []Shipment{rush}, []Charge{paid, total}, false},
		{"negative net shipping", -200, nil, []Charge{discount, total}, false},
		{"positive discount", 200, nil, []Charge{row("Free Shipping:", 200), total}, false},
		{"promotion cannot reduce shipping", 399, nil, []Charge{paid, row("Promotion applied::", -200), total}, false},
		{"wrong total", 0, nil, []Charge{free, row("Order Total:", 1211)}, false},
		{"not last", 0, nil, []Charge{total, free}, false},
		{"missing total", 0, nil, []Charge{free}, false},
		{"duplicate total", 0, nil, []Charge{free, total, total}, false},
		{"duplicate promotion", 0, nil, []Charge{promo, promo, free, total}, false},
		{"duplicate items", 0, nil, []Charge{row("Items:", 200), row("Items (1):", 200), free, total}, false},
		{"duplicate import fees", 0, nil, []Charge{row("Import Fees Deposit:", 20), row("Import Fees Deposit", 20), free, total}, false},
		{"unknown charge", 0, nil, []Charge{row("Gift card:", 1), free, total}, false},
		{"missing tax amount", 0, nil, []Charge{{Label: "Estimated GST/HST:"}, free, total}, false},
		{"negative tax", 0, nil, []Charge{row("Estimated GST/HST:", -1), free, total}, false},
		{"positive promotion", 0, nil, []Charge{row("Promotion applied::", 1), free, total}, false},
		{"unselected reward", 399, []Shipment{rush}, []Charge{paid, discount, reward, total}, false},
		{"near miss reward", 0, []Shipment{shipment("No-Rushed", 0)}, []Charge{free, reward, total}, false},
		{"out of range", 0, nil, []Charge{row("Items:", 1000000000), free, total}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := verifyCharges(Quote{TotalCents: 1210, ShippingCents: tc.shipping, Shipments: tc.shipments, Breakdown: tc.rows})
			if tc.valid && err != nil || !tc.valid && !errors.Is(err, errVerification) {
				t.Fatalf("valid=%v, got %v", tc.valid, err)
			}
		})
	}
}
