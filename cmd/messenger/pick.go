package main

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

func sameWords(value, choice string) bool {
	return strings.EqualFold(strings.TrimSpace(value), strings.TrimSpace(choice))
}

func containsWords(value, choice string) bool {
	split := func(s string) []string {
		return strings.FieldsFunc(accents.Replace(strings.ToLower(s)), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
	}
	have, want := split(value), split(choice)
	for _, word := range want {
		if !slices.Contains(have, word) {
			return false
		}
	}
	return len(want) > 0
}

// offers reports whether a choice is exactly one of the values Amazon lists.
func (s productSelection) offers(choice string) bool {
	for _, values := range s.Product.Variants {
		for _, value := range values {
			if sameWords(value, choice) {
				return true
			}
		}
	}
	return false
}

// matches finds the numbers of the variants that fit every choice. Details the
// choices leave out stay as currently selected when that gives a single answer.
func (s productSelection) matches(choices []string) []int {
	var all, kept []int
	for i, id := range slices.Sorted(maps.Keys(s.Product.Variants)) {
		values := s.Product.Variants[id]
		named := map[string]bool{}
		fits := true
		for _, choice := range choices {
			match := containsWords
			if s.offers(choice) {
				match = sameWords
			}
			found := false
			for key, value := range values {
				if match(value, choice) {
					named[key], found = true, true
				}
			}
			fits = fits && found
		}
		if !fits {
			continue
		}
		all = append(all, i+1)
		same := true
		for key, value := range values {
			same = same && (named[key] || s.Item.Variant[key] == value)
		}
		if same {
			kept = append(kept, i+1)
		}
	}
	if len(kept) == 1 {
		return kept
	}
	return all
}

// options describes the public product choices for the shopping model.
func (s productSelection) options() string {
	const limit = 60
	values := map[string][]string{}
	for _, id := range slices.Sorted(maps.Keys(s.Product.Variants)) {
		for key, value := range s.Product.Variants[id] {
			if len(values[key]) < limit && !slices.Contains(values[key], value) {
				values[key] = append(values[key], value)
			}
		}
	}
	data, err := json.Marshal(values)
	if err != nil {
		return ""
	}
	return string(data)
}

// pickPlain reads answers such as "isa ka black lang" that name listed choices.
func (c *conversation) pickPlain(ctx context.Context, text string) (string, bool) {
	if c.step != askQuantity && c.step != askChoice || len(c.product.Product.Variants) == 0 {
		return "", false
	}
	listed := func(words []string) []string {
		if phrase := strings.Join(words, " "); c.product.offers(phrase) {
			return []string{phrase}
		}
		for _, word := range words {
			if !c.product.offers(word) {
				return nil
			}
		}
		return words
	}
	words := strings.Fields(casualWords(plainWords(text)))
	for i := range words {
		words[i] = strings.Trim(words[i], ".,!?")
	}
	if choices := listed(words); len(choices) > 0 {
		return c.pick(ctx, 0, choices), true
	}
	if len(words) < 2 {
		return "", false
	}
	last := len(words) - 1
	for _, split := range []struct {
		number string
		rest   []string
	}{{words[0], words[1:]}, {words[last], words[:last]}} {
		n, ok := numberWords[split.number]
		if !ok {
			n, _ = strconv.Atoi(split.number)
		}
		if choices := listed(split.rest); n > 0 && len(choices) > 0 {
			return c.pick(ctx, n, choices), true
		}
	}
	return "", false
}

// pick selects a variant by its choices and adds it when a quantity is given.
func (c *conversation) pick(ctx context.Context, quantity int, choices []string) string {
	if c.product.Item.ASIN == "" {
		return c.lang.text(needProduct)
	}
	if len(choices) > 0 {
		if len(c.product.Product.Variants) == 0 {
			reply := c.lang.text("This item comes in only one style.")
			if c.product.unavailable() == "" {
				c.step = askQuantity
				reply += " " + c.lang.text("How many do you want?")
			}
			return reply
		}
		found := c.product.matches(choices)
		c.wanted = 0
		switch len(found) {
		case 0:
			c.wanted = quantity
			return c.lang.text("I don't see that one for this item.") + "\n" + c.direct(ctx, "variants", "")
		case 1:
		default:
			c.wanted = quantity
			return c.narrow(found)
		}
		ids := slices.Sorted(maps.Keys(c.product.Product.Variants))
		if id := ids[found[0]-1]; id != c.product.Item.ASIN {
			reply := c.direct(ctx, fmt.Sprintf("variant %d", found[0]), "")
			if quantity == 0 || c.product.Item.ASIN != id || c.product.unavailable() != "" {
				return reply
			}
		}
	}
	if quantity == 0 {
		if len(choices) > 0 && c.product.unavailable() == "" && len(c.product.Product.Fields) == 0 {
			c.step = askQuantity
			return c.product.picked()
		}
		return c.showProduct()
	}
	return c.direct(ctx, fmt.Sprintf("add %d", quantity), "")
}

func (c *conversation) narrow(found []int) string {
	const size = 8
	p := c.product.Product
	ids := slices.Sorted(maps.Keys(p.Variants))
	lines := []string{c.lang.text("Which one do you want?")}
	for _, n := range found[:min(size, len(found))] {
		id := ids[n-1]
		c.photos = append(c.photos, photo{p.VariantImages[id], n})
		lines = append(lines, fmt.Sprintf("%d. %s", n, choiceLabel(p.Variants[id])))
	}
	lines = append(lines, "", c.lang.text("Just send me the number."))
	if len(found) > size {
		lines = append(lines, c.lang.text("Want another color, size or style? Reply CHOICES."))
	}
	c.step = askChoice
	c.more = ""
	return strings.Join(lines, "\n")
}
