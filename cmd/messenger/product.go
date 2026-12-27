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
	ASIN          string                       `json:"asin"`
	Title         string                       `json:"title"`
	Price         string                       `json:"price"`
	Quantities    []int                        `json:"quantities"`
	Variants      map[string]map[string]string `json:"variants"`
	Images        []string                     `json:"images"`
	VariantImages map[string]string            `json:"variant_images"`
	Customizable  bool                         `json:"customizable"`
	Fields        []productField               `json:"fields"`
	Ready         bool                         `json:"ready"`
	Unsupported   string                       `json:"unsupported"`

	// Read by the shopping model to answer questions.
	Byline         string            `json:"byline,omitempty"`
	Rating         float64           `json:"rating,omitempty"`
	RatingCount    int               `json:"rating_count,omitempty"`
	Features       []string          `json:"features,omitempty"`
	Description    string            `json:"description,omitempty"`
	Specifications map[string]string `json:"specifications,omitempty"`
	ListPrice      string            `json:"list_price,omitempty"`
	Availability   string            `json:"availability,omitempty"`
	Seller         string            `json:"seller,omitempty"`
	ShipsFrom      string            `json:"ships_from,omitempty"`
	Delivery       string            `json:"delivery,omitempty"`
	Returns        string            `json:"returns,omitempty"`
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
	more    string
	photos  []photo
}

const needProduct = "Send me an Amazon link first."

func (s productSelection) unavailable() string {
	p := s.Product
	switch {
	case s.Item.ASIN == "":
		return s.lang.text(needProduct)
	case p.Unsupported != "":
		return s.lang.text("Sorry, I can't order this one for you. Please send me a different link.")
	case p.Customizable && !s.Item.AcceptTerms:
		return s.lang.format("This item can be personalized. Please read the terms first at https://www.amazon.ca/dp/%s\nIf you agree, reply ACCEPT TERMS.", p.ASIN)
	case !p.Ready:
		return s.lang.text("This item isn't ready to add yet. Please finish the choices above.")
	}
	return ""
}

func (s productSelection) check(quantity int) string {
	if problem := s.unavailable(); problem != "" {
		return problem
	}
	if quantity < 1 || quantity > 10 {
		return s.lang.text("I can only get 1 to 10 of these. Pick a number in there.")
	}
	if allowed := s.Product.Quantities; len(allowed) != 0 && !slices.Contains(allowed, quantity) {
		return s.lang.format("Please choose one of these amounts: %s.", numberList(allowed))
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

func numberList(numbers []int) string {
	return strings.Trim(strings.Join(strings.Fields(fmt.Sprint(numbers)), ", "), "[]")
}

func shortTitle(title string, limit int) string {
	title = strings.Join(strings.Fields(title), " ")
	runes := []rune(title)
	if len(runes) <= limit {
		return title
	}
	title = string(runes[:limit])
	if i := strings.LastIndexByte(title, ' '); i > limit/2 {
		title = title[:i]
	}
	return strings.TrimRight(title, " ,;:-") + "…"
}

func choiceLabel(values map[string]string) string {
	var parts []string
	for _, key := range slices.Sorted(maps.Keys(values)) {
		parts = append(parts, values[key])
	}
	return strings.Join(parts, ", ")
}

func (s productSelection) summary() string {
	p := s.Product
	if p.ASIN == "" {
		return s.lang.text(needProduct)
	}
	lines := []string{shortTitle(p.Title, 90)}
	if p.Price == "" {
		lines = append(lines, s.lang.text("I can't see the price yet. I'll show you the full price before you buy anything."))
	} else {
		lines = append(lines, s.lang.format("It's %s.", p.Price))
	}
	if len(s.Item.Variant) > 0 {
		lines = append(lines, s.lang.format("Selected: %s", choiceLabel(s.Item.Variant)))
	}
	for i, f := range p.Fields {
		line := fmt.Sprintf("%d. %s", i+1, f.Label)
		if value, ok := s.Item.Customization[f.Label]; ok {
			line += " = " + value
		} else {
			if f.Required {
				line += s.lang.text(" (needed)")
			}
			if f.MaxLength > 0 {
				line += s.lang.format(" (up to %d letters)", f.MaxLength)
			}
			if f.Selected != "" {
				line += s.lang.format(" (usually %s)", f.Selected)
			}
		}
		lines = append(lines, line)
	}
	if len(p.Fields) > 0 {
		lines = append(lines, "", s.lang.text("Fill these in from top to bottom. For number 1, reply SET 1 and your answer. To see the choices, reply OPTIONS 1."))
	}
	lines = append(lines, "")
	if problem := s.unavailable(); problem != "" {
		lines = append(lines, problem)
	} else {
		lines = append(lines, s.lang.text("How many do you want?"))
		if n := p.Quantities; len(n) > 0 && len(n) < 10 {
			lines = append(lines, s.lang.format("You can order: %s.", numberList(n)))
		}
	}
	if len(p.Variants) > 1 {
		lines = append(lines, s.lang.text("Want another color, size or style? Reply CHOICES."))
	}
	return strings.Join(lines, "\n")
}

// picked confirms a chosen color or size without showing the whole product again.
func (s productSelection) picked() string {
	text := s.lang.format("Selected: %s", choiceLabel(s.Item.Variant))
	if s.Product.Price != "" {
		text += "\n" + s.lang.format("It's %s.", s.Product.Price)
	}
	text += "\n\n" + s.lang.text("How many do you want?")
	if n := s.Product.Quantities; len(n) > 0 && len(n) < 10 {
		text += "\n" + s.lang.format("You can order: %s.", numberList(n))
	}
	return text
}

func (s *productSelection) productPage(values []string, page, command string, variants map[string]map[string]string) string {
	const size = 8
	n := 1
	if page != "" {
		n, _ = strconv.Atoi(page)
	}
	s.more = ""
	if n < 1 || n > (len(values)+size-1)/size {
		return s.lang.text("There's nothing more to show.")
	}
	var lines []string
	for i := (n - 1) * size; i < min(n*size, len(values)); i++ {
		label := values[i]
		if variants != nil {
			s.photos = append(s.photos, photo{s.Product.VariantImages[label], i + 1})
			if name := choiceLabel(variants[label]); name != "" {
				label = name
			}
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, label))
	}
	if n*size < len(values) {
		s.more = fmt.Sprintf("%s %d", command, n+1)
		lines = append(lines, s.lang.text("To see more, reply MORE."))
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
				return s.lang.text("This item comes in only one style."), true
			}
			ids := slices.Sorted(maps.Keys(p.Variants))
			if cmd == "variants" {
				return s.lang.text("Which one do you want?") + "\n" + s.productPage(ids, arg, "variants", p.Variants) + "\n\n" + s.lang.text("Just send me the number."), true
			}
			n, _ := strconv.Atoi(arg)
			if n < 1 || n > len(ids) {
				return s.lang.text("That number isn't on the list. Reply CHOICES to see it again."), true
			}
			next = item{ASIN: ids[n-1], Variant: p.Variants[ids[n-1]]}
		case "accept":
			if !strings.EqualFold(arg, "terms") {
				return "", false
			}
			if !p.Customizable {
				return s.lang.text("There are no terms to accept for this item."), true
			}
			next.AcceptTerms = true
		case "set", "options":
			id, value, _ := strings.Cut(arg, " ")
			value = strings.TrimSpace(value)
			n, _ := strconv.Atoi(id)
			if !next.AcceptTerms || n < 1 || n > len(p.Fields) {
				return s.lang.text("That number isn't on the list. Reply PRODUCT to see it again."), true
			}
			f := p.Fields[n-1]
			if cmd == "options" {
				if f.Type == "text" {
					return s.lang.format("Reply SET %s and your text.", id), true
				}
				return s.productPage(f.Values, value, "options "+id, nil) + "\n\n" + s.lang.format("Reply SET %s and your choice, exactly as written.", id), true
			}
			if value == "" || len(value) > 512 || strings.ContainsFunc(value, unicode.IsControl) ||
				f.Type != "text" && !slices.Contains(f.Values, value) ||
				f.MaxLength > 0 && len(utf16.Encode([]rune(value))) > f.MaxLength {
				return s.lang.format("That doesn't work for %s. Reply OPTIONS %s for help.", f.Label, id), true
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
		return s.lang.text("Sorry, I couldn't find that product. Please check the link or try again in a minute."), true
	}
	if strings.TrimSpace(p.Price) == "" {
		p.Price = ""
	}
	next.Variant = p.Variants[p.ASIN]
	*s = productSelection{lang: s.lang, Item: next, Product: p}
	s.photos = []photo{{url: p.photo()}}
	return s.summary(), true
}
