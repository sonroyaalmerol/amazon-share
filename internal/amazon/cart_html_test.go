package amazon

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestCartReviewHTML(t *testing.T) {
	const row = `<div class="sc-list-item" data-itemid="row" data-asin="B000ABC123" data-quantity="2" data-isselected="1"></div>`
	const page = `<section id="sc-active-cart" data-cart-total-item-count="2">` + row + `</section>`
	rows, err := parseCartHTML(strings.NewReader(page + row))
	if err != nil || !slices.Equal(rows, []cartRow{{"row", "B000ABC123", 2, true}}) {
		t.Fatalf("unexpected active rows %+v, %v", rows, err)
	}
	if err := checkTicksOwned(rows, owned("B000ABC123", "row", 2)); err != nil {
		t.Fatal(err)
	}
	if err := checkTicksOwned(rows, owned("B000DEF456", "row", 2)); !errors.Is(err, errOutsideRowTicked) {
		t.Fatalf("changed ASIN accepted: %v", err)
	}
	for name, html := range map[string]string{
		"hidden cart":        "<template>" + page + "</template>",
		"hidden item":        strings.Replace(page, "data-asin", "hidden data-asin", 1),
		"login":              "<html>Sign in</html>",
		"duplicate root":     page + page,
		"duplicate ID":       strings.Replace(strings.Replace(page, row, row+row, 1), `count="2"`, `count="4"`, 1),
		"missing selection":  strings.Replace(page, `data-isselected="1"`, "", 1),
		"missing ID":         strings.Replace(page, `data-itemid="row"`, "", 1),
		"inconsistent total": strings.Replace(page, `count="2"`, `count="3"`, 1),
		"removed":            strings.Replace(page, "data-asin", `data-removed="true" data-asin`, 1),
		"oversize":           page + strings.Repeat(" ", maxCartHTML),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseCartHTML(strings.NewReader(html)); !errors.Is(err, errVerification) {
				t.Fatalf("want verification error, got %v", err)
			}
		})
	}
}
