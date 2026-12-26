package amazon

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
)

type Option struct {
	Label      string `json:"label"`
	PriceCents int    `json:"price_cents"`
}

type Shipment struct {
	ASINs    []string `json:"asins"`
	Options  []Option `json:"options"`
	Selected Option   `json:"selected"`
}

type Choice struct {
	ASINs []string `json:"asins"`
	Option
}

type Charge struct {
	Label       string `json:"label"`
	AmountCents *int   `json:"amount_cents"`
}

type CheckoutItem struct {
	ASIN       string `json:"asin"`
	Quantity   int    `json:"quantity"`
	Title      string `json:"title,omitempty"`
	Seller     string `json:"seller,omitempty"`
	PriceCents *int   `json:"price_cents,omitempty"`
}

type Quote struct {
	Address       string         `json:"-"`
	Breakdown     []Charge       `json:"breakdown,omitempty"`
	Items         []CheckoutItem `json:"items,omitempty"`
	TotalCents    int            `json:"total_cents"`
	ShippingCents int            `json:"shipping_cents"`
	Shipments     []Shipment     `json:"shipments"`
}

const maxOptionLabel = 256

var errDeliveryChoice = errors.New("delivery choice not offered")

func (o Option) Valid() bool {
	if o.Label == "" || o.PriceCents < 0 || len(o.Label) > maxOptionLabel {
		return false
	}
	return o.Label == strings.TrimSpace(o.Label) &&
		strings.IndexFunc(o.Label, unicode.IsControl) < 0 &&
		!strings.ContainsRune(o.Label, unicode.ReplacementChar)
}

func sameASINs(a, b []string) bool {
	sortedA := slices.Sorted(slices.Values(a))
	sortedB := slices.Sorted(slices.Values(b))
	return slices.Equal(sortedA, sortedB)
}

func validASINs(asins []string) bool {
	if len(asins) == 0 {
		return false
	}
	seen := make(map[string]bool, len(asins))
	for _, asin := range asins {
		if !productID.MatchString(asin) || seen[asin] {
			return false
		}
		seen[asin] = true
	}
	return true
}

func ValidChoices(lines []Line, choices []Choice) bool {
	lineASINs := make(map[string]bool, len(lines))
	for _, line := range lines {
		lineASINs[line.ASIN] = true
	}
	used := make(map[string]bool)
	for _, choice := range choices {
		if !validASINs(choice.ASINs) || !choice.Option.Valid() {
			return false
		}
		for _, asin := range choice.ASINs {
			if !lineASINs[asin] || used[asin] {
				return false
			}
			used[asin] = true
		}
	}
	return true
}

func (s Shipment) offers(option Option) bool {
	for _, offered := range s.Options {
		if offered == option {
			return true
		}
	}
	return false
}

func (q Quote) Match(choices []Choice) error {
	matched := make(map[int]bool, len(q.Shipments))
	for _, choice := range choices {
		if !validASINs(choice.ASINs) || !choice.Option.Valid() {
			return fmt.Errorf("%w: invalid choice", errDeliveryChoice)
		}
		match := -1
		for index, shipment := range q.Shipments {
			if sameASINs(shipment.ASINs, choice.ASINs) {
				match = index
				break
			}
		}
		if match < 0 {
			return fmt.Errorf("%w: no shipment for %s", errDeliveryChoice, strings.Join(choice.ASINs, ", "))
		}
		if matched[match] {
			return fmt.Errorf("%w: duplicate choice for shipment %s", errDeliveryChoice, strings.Join(choice.ASINs, ", "))
		}
		if !q.Shipments[match].offers(choice.Option) {
			return fmt.Errorf("%w: option %s for %s", errDeliveryChoice, choice.Label, strings.Join(choice.ASINs, ", "))
		}
		matched[match] = true
	}
	return nil
}
