package amazon

import (
	"fmt"
	"regexp"
)

var (
	countedItems   = regexp.MustCompile(`^Items \([0-9]+\):$`)
	noRushDelivery = regexp.MustCompile(`(?i)^no-rush\b`)
	errCharges     = fmt.Errorf("%w: invalid checkout amounts", errVerification)
)

func verifyCharges(q Quote) error {
	if q.TotalCents <= 0 || q.TotalCents > maxReviewCents || q.ShippingCents < 0 || q.ShippingCents > maxReviewCents {
		return errCharges
	}
	var deliveryCents int64
	allPriced, noRush := len(q.Shipments) > 0, false
	for _, s := range q.Shipments {
		if s.Selected == (Option{}) && len(s.Options) == 0 {
			allPriced = false
			continue
		}
		if len(q.Breakdown) == 0 || !s.Selected.Valid() || s.Selected.PriceCents > maxReviewCents {
			return errCharges
		}
		noRush = noRush || noRushDelivery.MatchString(s.Selected.Label)
		deliveryCents += int64(s.Selected.PriceCents)
	}
	if len(q.Breakdown) == 0 {
		return nil
	}
	if q.Breakdown[len(q.Breakdown)-1].Label != "Order Total:" || (allPriced && deliveryCents != int64(q.ShippingCents)) {
		return errCharges
	}

	seen := make(map[string]bool)
	shipping := 0
	for _, row := range q.Breakdown {
		label := row.Label
		if countedItems.MatchString(label) {
			label = "Items:"
		} else if label == "Import Fees Deposit" {
			label = "Import Fees Deposit:"
		}
		if seen[label] {
			return errCharges
		}
		seen[label] = true
		if label == "Promotion applied::" && row.AmountCents == nil {
			continue
		}
		if row.AmountCents == nil {
			return errCharges
		}
		cents := *row.AmountCents
		if cents < -maxReviewCents || cents > maxReviewCents {
			return errCharges
		}
		switch label {
		case "Order Total:":
			if cents != q.TotalCents {
				return errCharges
			}
		case "Shipping & Handling:":
			if cents < 0 {
				return errCharges
			}
			shipping += cents
		case "Free Shipping:":
			if cents > 0 {
				return errCharges
			}
			shipping += cents
		case "No-Rush Reward:", "Subscription saving:", "Promotion applied::":
			if cents > 0 || (label == "No-Rush Reward:" && !noRush) {
				return errCharges
			}
		case "Items:", "Estimated Regulatory Fees:", "Estimated GST/HST:", "Estimated PST/RST/QST:", "Import Fees Deposit:":
			if cents < 0 {
				return errCharges
			}
		default:
			return errCharges
		}
	}
	if (!seen["Shipping & Handling:"] && !seen["Free Shipping:"]) || shipping != q.ShippingCents {
		return errCharges
	}
	return nil
}
