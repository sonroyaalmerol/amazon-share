package main

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
)

type item struct {
	ASIN          string            `json:"asin"`
	Variant       map[string]string `json:"variant,omitempty"`
	Customization map[string]string `json:"customization,omitempty"`
	AcceptTerms   bool              `json:"accept_customization_terms,omitempty"`
}

type product struct {
	ASIN         string                       `json:"asin"`
	Title        string                       `json:"title"`
	Price        string                       `json:"price"`
	Quantities   []int                        `json:"quantities"`
	Variants     map[string]map[string]string `json:"variants"`
	Customizable bool                         `json:"customizable"`
	Fields       []productField               `json:"fields"`
	Ready        bool                         `json:"ready"`
	Unsupported  string                       `json:"unsupported"`
}

type productField struct {
	Label     string   `json:"label"`
	Type      string   `json:"type"`
	Required  bool     `json:"required"`
	Values    []string `json:"values"`
	Selected  string   `json:"selected"`
	MaxLength int      `json:"max_length"`
}

type productSelection struct {
	lang    language
	Item    item
	Product product
}

const needProduct = "Send an Amazon.ca link or asin B012345678 first."

func (s productSelection) unavailable() string {
	p := s.Product
	switch {
	case s.Item.ASIN == "":
		return s.lang.text(needProduct)
	case p.Unsupported != "":
		return s.lang.text("This selection is unavailable. Amazon reports ") + p.Unsupported + "."
	case p.Customizable && !s.Item.AcceptTerms:
		return s.lang.text("Review the customization terms at https://www.amazon.ca/dp/") + p.ASIN + s.lang.text(" and send accept terms if you agree.")
	case !p.Ready:
		return s.lang.text("This selection isn't ready to add. Send product to review your options.")
	}
	return ""
}

func (s productSelection) check(quantity int) string {
	if problem := s.unavailable(); problem != "" {
		return problem
	}
	if quantity < 1 || quantity > 10 {
		return s.lang.text("Choose a quantity from 1 to 10.")
	}
	if allowed := s.Product.Quantities; len(allowed) != 0 && !slices.Contains(allowed, quantity) {
		return fmt.Sprintf(s.lang.text("Choose an available quantity from %v."), allowed)
	}
	return ""
}

func variantLabel(values map[string]string) string {
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(values)) {
		label := strings.ReplaceAll(strings.TrimSuffix(key, "_name"), "_", " ")
		parts = append(parts, label+" "+values[key])
	}
	return strings.Join(parts, ", ")
}

func (s productSelection) summary() string {
	p := s.Product
	if p.ASIN == "" {
		return s.lang.text(needProduct)
	}
	price := p.Price
	if price == "" {
		price = s.lang.text("Price unavailable")
	}
	lines := []string{p.Title, price, p.ASIN}
	if len(s.Item.Variant) > 0 {
		lines = append(lines, variantLabel(s.Item.Variant))
	}
	if len(p.Variants) > 0 {
		lines = append(lines, s.lang.text("Send variants to see the available choices."))
	}
	for i, f := range p.Fields {
		line := fmt.Sprintf("%d. %s", i+1, f.Label)
		if f.Required {
			line += s.lang.text(" (required)")
		}
		if f.MaxLength > 0 {
			line += fmt.Sprintf(s.lang.text(" (max %d)"), f.MaxLength)
		}
		if value, ok := s.Item.Customization[f.Label]; ok {
			line += " = " + value
		} else if f.Selected != "" {
			line += s.lang.text(" (suggested ") + f.Selected + ")"
		}
		lines = append(lines, line)
	}
	if len(p.Fields) > 0 {
		lines = append(lines, s.lang.text("Send options N to see choices for field N. Send set N value in order, including defaults. Editing a field clears later answers."))
	}
	if len(p.Quantities) > 0 {
		lines = append(lines, fmt.Sprintf(s.lang.text("Quantities %v"), p.Quantities))
	}
	if problem := s.unavailable(); problem != "" {
		lines = append(lines, problem)
	} else {
		lines = append(lines, s.lang.text("Send add N to add to your cart or buy N to start a single-item cart. N is the quantity."))
	}
	return strings.Join(lines, "\n")
}

func (s productSelection) productPage(values []string, page, command string, variants map[string]map[string]string) string {
	const size = 8
	n := 1
	if page != "" {
		n, _ = strconv.Atoi(page)
	}
	if n < 1 || n > (len(values)+size-1)/size {
		return s.lang.text("That page isn't available.")
	}
	var lines []string
	for i := (n - 1) * size; i < min(n*size, len(values)); i++ {
		label := values[i]
		if variants != nil {
			label += " " + variantLabel(variants[label])
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, label))
	}
	if n*size < len(values) {
		lines = append(lines, fmt.Sprintf(s.lang.text("For more send %s %d."), command, n+1))
	}
	return strings.Join(lines, "\n")
}

func (s *productSelection) handle(ctx context.Context, client *http.Client, token, text string) (string, bool) {
	if token == "" {
		return "", false
	}
	text = strings.TrimSpace(text)
	next := s.Item
	if asin := productASIN(text); asin != "" {
		next = item{ASIN: asin}
	} else {
		cmd, arg, _ := strings.Cut(text, " ")
		cmd, arg = strings.ToLower(cmd), strings.TrimSpace(arg)
		p := s.Product
		switch cmd {
		case "product":
			return s.summary(), true
		case "variants", "variant":
			if len(p.Variants) == 0 {
				return s.lang.text("No variants to choose from."), true
			}
			ids := slices.Sorted(maps.Keys(p.Variants))
			if cmd == "variants" {
				return s.productPage(ids, arg, "variants", p.Variants) + s.lang.text("\nSend variant N to select a number."), true
			}
			n, _ := strconv.Atoi(arg)
			if n < 1 || n > len(ids) {
				return s.lang.text("Send variants to see valid numbers."), true
			}
			next = item{ASIN: ids[n-1], Variant: p.Variants[ids[n-1]]}
		case "accept":
			if !strings.EqualFold(arg, "terms") {
				return "", false
			}
			if !p.Customizable {
				return s.lang.text("No customization terms to accept."), true
			}
			next.AcceptTerms = true
		case "set", "options":
			id, value, _ := strings.Cut(arg, " ")
			value = strings.TrimSpace(value)
			n, _ := strconv.Atoi(id)
			if !next.AcceptTerms || n < 1 || n > len(p.Fields) {
				return s.lang.text("Send product to see your customization fields."), true
			}
			f := p.Fields[n-1]
			if cmd == "options" {
				if f.Type == "text" {
					return s.lang.text("Send set ") + id + s.lang.text(" followed by your text."), true
				}
				return s.productPage(f.Values, value, "options "+id, nil) + s.lang.text("\nSend set ") + id + s.lang.text(" followed by the exact value."), true
			}
			if value == "" || len(value) > 512 || strings.ContainsFunc(value, unicode.IsControl) ||
				f.Type != "text" && !slices.Contains(f.Values, value) ||
				f.MaxLength > 0 && len(utf16.Encode([]rune(value))) > f.MaxLength {
				return s.lang.text("Check the value for ") + f.Label + s.lang.text(". Send options ") + id + s.lang.text(" for help."), true
			}
			next.Customization = map[string]string{f.Label: value}
			for _, earlier := range p.Fields[:n-1] {
				if answer, ok := s.Item.Customization[earlier.Label]; ok {
					next.Customization[earlier.Label] = answer
				}
			}
		default:
			return "", false
		}
	}

	*s = productSelection{lang: s.lang}
	var p product
	if api(ctx, client, token, "/products/options", "", next, &p) != nil ||
		p.ASIN != next.ASIN || strings.TrimSpace(p.Title) == "" ||
		len(next.Variant) > 0 && !maps.Equal(next.Variant, p.Variants[p.ASIN]) {
		return s.lang.text("I couldn't look up this product."), true
	}
	if strings.TrimSpace(p.Price) == "" {
		p.Price = ""
	}
	next.Variant = p.Variants[p.ASIN]
	*s = productSelection{lang: s.lang, Item: next, Product: p}
	return s.summary(), true
}
