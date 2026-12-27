package main

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// bold uses Messenger's own markup.
func bold(s string) string { return "*" + strings.ReplaceAll(s, "*", "") + "*" }

func sentence(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	return string(unicode.ToUpper(r)) + s[size:]
}

func (s shipmentStatus) describe(lang language) string {
	text := lang.status(s.Status)
	if timing := strings.Join(strings.Fields(s.Timing), " "); timing != "" {
		text += ", " + timing
	}
	return text
}

// progress shows where an order is, with every item under its own package.
func (o order) progress(lang language) string {
	if len(o.Tracking) > 1 {
		return "📦 " + bold(lang.format("Your order is in %d packages", len(o.Tracking))) + "\n\n" + o.packages(lang, "\n\n")
	}
	return "📦 " + bold(sentence(o.state(lang))) + "\n" + o.itemList(lang)
}

// summary is a compact entry for the list of orders.
func (o order) summary(lang language) string {
	date := ""
	if !o.Created.IsZero() {
		date = o.Created.Format("Jan 2") + ": "
	}
	if len(o.Tracking) > 1 {
		return bold(date+lang.format("%d packages", len(o.Tracking))) + "\n" + o.packages(lang, "\n")
	}
	return bold(date+sentence(o.state(lang))) + "\n" + o.itemList(lang)
}

// state describes an order that is not split into packages.
func (o order) state(lang language) string {
	if len(o.Tracking) != 1 {
		return lang.status(o.Status)
	}
	// Amazon may go back to an arrival estimate after an order has shipped.
	shipment := o.Tracking[0]
	if shipment.Status == "arriving" {
		shipment.Status = o.Status
	}
	return shipment.describe(lang)
}

func (o order) packages(lang language, gap string) string {
	seen := map[string]int{}
	for _, shipment := range o.Tracking {
		for _, asin := range shipment.ASINs {
			seen[asin]++
		}
	}
	var blocks []string
	for i, shipment := range o.Tracking {
		block := bold(lang.format("Package %d of %d: %s", i+1, len(o.Tracking), shipment.describe(lang)))
		for _, l := range o.Items {
			if slices.Contains(shipment.ASINs, l.ASIN) {
				// Amazon does not say how many units are in each package.
				block += "\n• " + o.describe(l, seen[l.ASIN] == 1)
			}
		}
		blocks = append(blocks, block)
	}
	var rest []string
	for _, l := range o.Items {
		if seen[l.ASIN] == 0 {
			rest = append(rest, "• "+o.describe(l, true))
		}
	}
	if len(rest) > 0 {
		heading := "Package not known yet:"
		if len(seen) == 0 {
			heading = "Items in this order:"
		}
		blocks = append(blocks, bold(lang.text(heading))+"\n"+strings.Join(rest, "\n"))
	}
	return strings.Join(blocks, gap)
}

func (o order) itemList(lang language) string {
	var lines []string
	for _, l := range o.Items {
		lines = append(lines, "• "+o.describe(l, true))
	}
	if len(lines) == 0 {
		return lang.text("Your order")
	}
	return strings.Join(lines, "\n")
}

func (o order) describe(l line, count bool) string {
	title := ""
	if o.Quote != nil {
		for _, item := range o.Quote.Items {
			if item.ASIN == l.ASIN {
				title = item.Title
				break
			}
		}
	}
	text := l.describe(title)
	if !count {
		_, text, _ = strings.Cut(text, " × ")
	}
	return text
}
