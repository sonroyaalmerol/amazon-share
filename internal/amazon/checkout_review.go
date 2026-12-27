package amazon

import "fmt"

const maxReviewCents = 999_999_999

func verifyReview(q Quote, lines []Line, choices []Choice, confirmed *Quote) error {
	if !ValidLines(lines) || !ValidChoices(lines, choices) || len(q.Items) != len(lines) {
		return fmt.Errorf("%w: invalid checkout lines or choices", errVerification)
	}
	quantities := make(map[string]int, len(lines))
	for _, line := range lines {
		quantities[line.ASIN] = line.Quantity
	}
	for _, item := range q.Items {
		if quantity, ok := quantities[item.ASIN]; !ok || quantity != item.Quantity {
			return fmt.Errorf("%w: checkout items changed", errVerification)
		}
		delete(quantities, item.ASIN)
	}

	current := reviewShipments(q, lines)
	if current == nil {
		return fmt.Errorf("%w: invalid checkout totals or shipments", errVerification)
	}
	for _, choice := range choices {
		got := current[choice.ASINs[0]]
		if !sameASINs(got.ASINs, choice.ASINs) || got.Selected != choice.Option {
			return fmt.Errorf("%w: %w", errVerification, errDeliveryChoice)
		}
	}
	if confirmed == nil {
		return nil
	}
	if reviewShipments(*confirmed, lines) == nil || q.TotalCents > confirmed.TotalCents {
		return fmt.Errorf("%w: invalid confirmation or increased total", errVerification)
	}
	for _, want := range confirmed.Shipments {
		got := current[want.ASINs[0]]
		if !sameASINs(got.ASINs, want.ASINs) || got.Selected != want.Selected {
			return fmt.Errorf("%w: confirmed delivery changed", errVerification)
		}
		for _, option := range want.Options {
			if !got.offers(option) {
				return fmt.Errorf("%w: confirmed delivery option removed", errVerification)
			}
		}
	}
	return nil
}

func reviewShipments(q Quote, lines []Line) map[string]Shipment {
	if q.TotalCents <= 0 || q.TotalCents > maxReviewCents || q.ShippingCents < 0 || q.ShippingCents > maxReviewCents {
		return nil
	}
	byASIN := make(map[string]Shipment, len(lines))
	for _, shipment := range q.Shipments {
		if len(shipment.ASINs) == 0 {
			return nil
		}
		for _, asin := range shipment.ASINs {
			if _, duplicate := byASIN[asin]; duplicate {
				return nil
			}
			byASIN[asin] = shipment
		}
		offered := make(map[Option]bool, len(shipment.Options))
		for _, option := range shipment.Options {
			if !option.Valid() || option.PriceCents > maxReviewCents || offered[option] {
				return nil
			}
			offered[option] = true
		}
		if len(offered) == 0 {
			if shipment.Selected != (Option{}) {
				return nil
			}
		} else if !offered[shipment.Selected] {
			return nil
		}
	}
	if len(byASIN) != len(lines) {
		return nil
	}
	for _, line := range lines {
		if _, ok := byASIN[line.ASIN]; !ok {
			return nil
		}
	}
	return byASIN
}
