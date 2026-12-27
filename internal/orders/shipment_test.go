package orders

import (
	"slices"
	"testing"

	"github.com/sonroyaalmerol/amazon-share/internal/amazon"
)

func TestShipmentItems(t *testing.T) {
	tracking := amazon.Tracking{{Status: "shipped", ASINs: []string{"B000OTHER1", "B000000002", "B000000001"}}, {Status: "delivered", ASINs: []string{"B000OTHER1"}}}
	lines := []amazon.Line{{Item: amazon.Item{ASIN: "B000000001"}}, {Item: amazon.Item{ASIN: "B000000002"}}}
	keepOrdered(tracking, lines)
	if !slices.Equal(tracking[0].ASINs, []string{"B000000001", "B000000002"}) || tracking[1].ASINs != nil {
		t.Fatalf("want only ordered items, got %+v", tracking)
	}
	known := tracking[0]
	if !sameShipment(amazon.ShipmentStatus{Status: "shipped"}, known) {
		t.Fatal("missing items counted as news")
	}
	if sameShipment(known, amazon.ShipmentStatus{Status: "shipped"}) || sameShipment(amazon.ShipmentStatus{Status: "delivered"}, known) {
		t.Fatal("news ignored")
	}
}
