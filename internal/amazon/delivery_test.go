package amazon

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestChoiceJSONUsesFlatOptionFields(t *testing.T) {
	value := []byte(`{"asins":["B000ABC123"],"label":"Tomorrow","price_cents":599}`)
	var choice Choice
	if err := json.Unmarshal(value, &choice); err != nil {
		t.Fatalf("want a choice decoded from flat option fields, got %v", err)
	}
	if len(choice.ASINs) != 1 || choice.ASINs[0] != "B000ABC123" || choice.Label != "Tomorrow" || choice.PriceCents != 599 {
		t.Fatalf("want decoded choice with one ASIN and the offered option, got %+v", choice)
	}
	encoded, err := json.Marshal(choice)
	if err != nil {
		t.Fatal(err)
	}
	if string(encoded) != string(value) {
		t.Fatalf("want choice encoded as %s, got %s", value, encoded)
	}
}

func TestQuoteJSONCarriesShippingCents(t *testing.T) {
	value := Quote{TotalCents: 1909, ShippingCents: 699}
	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"shipping_cents":699`) {
		t.Fatalf("want quote JSON to carry shipping_cents 699, got %s", encoded)
	}
	var decoded Quote
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("want quote decoded from its own JSON, got %v", err)
	}
	if decoded.TotalCents != 1909 || decoded.ShippingCents != 699 {
		t.Fatalf("want decoded quote with total 1909 and shipping 699 cents, got %+v", decoded)
	}
}

func TestValidChoices(t *testing.T) {
	lines := []Line{
		{Item: Item{ASIN: "B000ABC123"}, Quantity: 1},
		{Item: Item{ASIN: "B000DEF456"}, Quantity: 1},
	}
	for _, tc := range []struct {
		name    string
		choices []Choice
		valid   bool
	}{
		{"no choices", nil, true},
		{"shipment of both lines", []Choice{{ASINs: []string{"B000ABC123", "B000DEF456"}, Option: Option{"Tomorrow", 0}}}, true},
		{"separate shipments", []Choice{
			{ASINs: []string{"B000ABC123"}, Option: Option{"Tomorrow", 0}},
			{ASINs: []string{"B000DEF456"}, Option: Option{"Tomorrow", 0}},
		}, true},
		{"unknown ASIN", []Choice{{ASINs: []string{"B000OTHER01"}, Option: Option{"Tomorrow", 0}}}, false},
		{"duplicate ASIN across choices", []Choice{
			{ASINs: []string{"B000ABC123"}, Option: Option{"Tomorrow", 0}},
			{ASINs: []string{"B000ABC123"}, Option: Option{"Monday", 0}},
		}, false},
		{"duplicate ASIN in one choice", []Choice{{ASINs: []string{"B000ABC123", "B000ABC123"}, Option: Option{"Tomorrow", 0}}}, false},
		{"empty ASIN list", []Choice{{Option: Option{"Tomorrow", 0}}}, false},
		{"empty label", []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"", 0}}}, false},
		{"unnormalized label", []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{" Tomorrow", 0}}}, false},
		{"negative price", []Choice{{ASINs: []string{"B000ABC123"}, Option: Option{"Tomorrow", -1}}}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ValidChoices(lines, tc.choices); got != tc.valid {
				t.Fatalf("want ValidChoices %v for %+v, got %v", tc.valid, tc.choices, got)
			}
		})
	}
}

func TestQuoteMatch(t *testing.T) {
	quote := Quote{
		TotalCents: 1210,
		Shipments: []Shipment{
			{ASINs: []string{"B000ABC123", "B000DEF456"}, Options: []Option{{"Tomorrow", 0}, {"Monday", 599}}, Selected: Option{"Tomorrow", 0}},
			{ASINs: []string{"B000GHI789"}, Options: []Option{{"Tomorrow", 0}}, Selected: Option{"Tomorrow", 0}},
		},
	}
	for _, tc := range []struct {
		name    string
		choices []Choice
		wantErr bool
	}{
		{"no choices keeps preselection", nil, false},
		{"matches shipment ASIN set in any order", []Choice{{ASINs: []string{"B000DEF456", "B000ABC123"}, Option: Option{"Monday", 599}}}, false},
		{"matches second shipment", []Choice{{ASINs: []string{"B000GHI789"}, Option: Option{"Tomorrow", 0}}}, false},
		{"unknown shipment", []Choice{{ASINs: []string{"B000OTHER01"}, Option: Option{"Tomorrow", 0}}}, true},
		{"missing option label", []Choice{{ASINs: []string{"B000GHI789"}, Option: Option{"Monday", 0}}}, true},
		{"wrong option price", []Choice{{ASINs: []string{"B000GHI789"}, Option: Option{"Tomorrow", 100}}}, true},
		{"duplicate shipment choice", []Choice{
			{ASINs: []string{"B000GHI789"}, Option: Option{"Tomorrow", 0}},
			{ASINs: []string{"B000GHI789"}, Option: Option{"Tomorrow", 0}},
		}, true},
		{"invalid choice", []Choice{{ASINs: []string{"B000GHI789"}, Option: Option{"", 0}}}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := quote.Match(tc.choices)
			if (err != nil) != tc.wantErr || tc.wantErr && !errors.Is(err, errDeliveryChoice) {
				t.Fatalf("want Match error %v for %+v, got %v", tc.wantErr, tc.choices, err)
			}
		})
	}
}

func TestTrackingAggregate(t *testing.T) {
	mixed := Tracking{{Status: "delivered"}, {Status: "cancelled"}}
	if mixed.Status() != "partially_delivered" {
		t.Fatal(mixed)
	}
	mixed = append(mixed, ShipmentStatus{Status: "shipped"})
	if mixed.Status() != "" {
		t.Fatal(mixed)
	}
}
