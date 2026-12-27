package main

import (
	"encoding/json"
	"testing"
)

func TestProgressListsEveryItem(t *testing.T) {
	const items = `"items":[{"asin":"B012345671","quantity":2},{"asin":"B012345672","quantity":1},{"asin":"B012345673","quantity":1}],
		"quote":{"items":[{"asin":"B012345671","title":"Hat"},{"asin":"B012345672","title":"Sock"},{"asin":"B012345673","title":"Mug"}]}`
	for name, tc := range map[string]struct{ order, want string }{
		"no packages yet": {`{"status":"ordered",` + items + `}`,
			"📦 *Ordered*\n• 2 × Hat\n• 1 × Sock\n• 1 × Mug"},
		"estimate after shipping": {`{"status":"shipped","tracking":[{"status":"arriving","timing":"tomorrow"}],` + items + `}`,
			"📦 *On its way, tomorrow*\n• 2 × Hat\n• 1 × Sock\n• 1 × Mug"},
		"split": {`{"status":"ordered","tracking":[{"status":"out_for_delivery","timing":"today","asins":["B012345671"]},{"status":"delivered","asins":["B012345672","B012345673"]}],` + items + `}`,
			"📦 *Your order is in 2 packages*\n\n*Package 1 of 2: out for delivery, today*\n• 2 × Hat\n\n*Package 2 of 2: delivered*\n• 1 × Sock\n• 1 × Mug"},
		"one item in both packages": {`{"status":"shipped","tracking":[{"status":"shipped","asins":["B012345671"]},{"status":"delivered","asins":["B012345671","B012345672"]}],` + items + `}`,
			"📦 *Your order is in 2 packages*\n\n*Package 1 of 2: on its way*\n• Hat\n\n*Package 2 of 2: delivered*\n• Hat\n• 1 × Sock\n\n*Package not known yet:*\n• 1 × Mug"},
		"packages without items": {`{"status":"shipped","tracking":[{"status":"shipped"},{"status":"delivered"}],` + items + `}`,
			"📦 *Your order is in 2 packages*\n\n*Package 1 of 2: on its way*\n\n*Package 2 of 2: delivered*\n\n*Items in this order:*\n• 2 × Hat\n• 1 × Sock\n• 1 × Mug"},
	} {
		t.Run(name, func(t *testing.T) {
			var o order
			if err := json.Unmarshal([]byte(tc.order), &o); err != nil {
				t.Fatal(err)
			}
			if got := o.progress(english); got != tc.want {
				t.Fatalf("got\n%s\nwant\n%s", got, tc.want)
			}
		})
	}
}
