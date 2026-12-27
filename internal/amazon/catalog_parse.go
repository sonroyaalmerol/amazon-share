package amazon

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"text/scanner"

	"github.com/PuerkitoBio/goquery"
)

var hiddenStyle = regexp.MustCompile(`(?i)(?:^|;)\s*(?:display\s*:\s*none|visibility\s*:\s*(?:hidden|collapse)|content-visibility\s*:\s*hidden)\s*(?:!important\s*)?(?:;|$)`)
var dimension = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
var errASIN = errors.New("missing or mismatched product ASIN")
var invalidVariants = errors.New("ambiguous or malformed variant data")

func catalogVisible(s *goquery.Selection) bool {
	if s.Length() != 1 || s.Closest("[hidden], [inert], [aria-hidden=true], .aok-hidden, .a-hidden, template, noscript").Length() > 0 {
		return false
	}
	for _, el := range s.Parents().AddSelection(s).EachIter() {
		if hiddenStyle.MatchString(el.AttrOr("style", "")) {
			return false
		}
	}
	return true
}

func parseCatalog(doc *goquery.Document, item Item) (Product, error) {
	if !item.Valid() || item.AcceptTerms {
		return Product{}, errConfigureVerification
	}
	button := doc.Find("#add-to-cart-button")
	formIDs := button.Closest("form").Find("input[name=ASIN]")
	ids := doc.Find("#ASIN")
	if ids.Length() == 0 {
		ids = formIDs
	}
	if ids.Length() == 0 {
		return Product{}, errASIN
	}
	// Subscribe & Save adds a second purchase form for the same product.
	for _, id := range ids.EachIter() {
		if id.AttrOr("value", "") != item.ASIN {
			return Product{}, errASIN
		}
	}
	p := Product{ASIN: item.ASIN, Title: catalogText(doc.Find("#productTitle").First())}
	if p.Title == "" {
		return Product{}, errors.New("missing product title")
	}
	for _, custom := range doc.Find("#gestalt-popover-button-announce").EachIter() {
		delayed := button.Length() == 0 && custom.Closest(".a-button.aok-hidden").Length() > 0 &&
			strings.EqualFold(catalogText(custom), "Customize now") && custom.Closest("[disabled], [hidden], template, noscript").Length() == 0
		if catalogVisible(custom) || delayed {
			p.Customizable = true
			break
		}
	}
	if !p.Customizable {
		p.Ready = button.Is("button:not([type=reset]), input[type=submit], input[type=image], input[type=button]") &&
			catalogVisible(button) && button.Closest("[disabled], [aria-disabled=true], .a-button-disabled").Length() == 0 &&
			!button.Is("[form]") && formIDs.Length() == 1 && formIDs.AttrOr("value", "") == item.ASIN &&
			!formIDs.Is("[form]") && formIDs.Closest("[disabled]").Length() == 0
		if !p.Ready {
			p.Unsupported = "no standard add-to-cart control"
		}
	}
	for _, opt := range doc.Find("select#quantity option").EachIter() {
		n, err := strconv.Atoi(opt.AttrOr("value", ""))
		if err == nil && n >= MinQuantity && n <= MaxQuantity && opt.Closest("[disabled], [aria-disabled=true]").Length() == 0 {
			p.Quantities = append(p.Quantities, n)
		}
	}
	const marker = "twister-js-init-dpx-data"
	var source string
	for _, s := range doc.Find("script").EachIter() {
		body := s.Text()
		if (s.AttrOr("id", "") == marker || strings.Contains(body, marker)) && strings.Contains(body, `"dimensionValuesDisplayData"`) {
			if source != "" {
				return Product{}, invalidVariants
			}
			source = body
		}
	}
	if source != "" {
		var err error
		p.Variants, err = variants(source)
		if err != nil {
			return Product{}, err
		}
	}
	if len(item.Variant) > 0 && !maps.Equal(p.Variants[item.ASIN], item.Variant) {
		return Product{}, errConfigureVerification
	}
	enrichCatalog(doc, &p)
	return p, nil
}

func variants(source string) (map[string]map[string]string, error) {
	var sc scanner.Scanner
	sc.Init(strings.NewReader(source))
	sc.Error = func(*scanner.Scanner, string) {}
	sc.Mode = scanner.ScanStrings | scanner.ScanChars | scanner.ScanRawStrings | scanner.ScanComments | scanner.SkipComments
	var stack []int
	var keys []string
	var rows map[string][]string
	parent := -1
	for tok := sc.Scan(); tok != scanner.EOF; tok = sc.Scan() {
		switch tok {
		case '{':
			stack = append(stack, sc.Offset)
		case '}':
			if len(stack) == 0 {
				return nil, invalidVariants
			}
			stack = stack[:len(stack)-1]
		case scanner.String:
			key := sc.TokenText()
			if key != `"dimensions"` && key != `"dimensionValuesDisplayData"` {
				continue
			}
			if sc.Scan() != ':' || len(stack) == 0 {
				return nil, invalidVariants
			}
			if parent != -1 && parent != stack[len(stack)-1] {
				return nil, invalidVariants
			}
			parent = stack[len(stack)-1]
			value := source[sc.Pos().Offset:]
			d := jsontext.NewDecoder(strings.NewReader(value))
			if key == `"dimensions"` {
				if keys != nil || json.UnmarshalDecode(d, &keys) != nil || len(keys) == 0 || len(keys) > 16 {
					return nil, invalidVariants
				}
			} else if rows != nil || json.UnmarshalDecode(d, &rows) != nil || rows == nil {
				return nil, invalidVariants
			}
			tail := strings.TrimSpace(value[d.InputOffset():])
			if len(tail) == 0 || (tail[0] != ',' && tail[0] != '}') {
				return nil, invalidVariants
			}
		}
	}
	if len(stack) != 0 || rows == nil || keys == nil {
		return nil, invalidVariants
	}
	for i, k := range keys {
		if !dimension.MatchString(k) || slices.Contains(keys[:i], k) {
			return nil, invalidVariants
		}
	}
	out := make(map[string]map[string]string, len(rows))
	for id, values := range rows {
		if len(values) != len(keys) {
			continue
		}
		row := make(map[string]string, len(keys))
		for i, k := range keys {
			row[k] = values[i]
		}
		if (Item{ASIN: id, Variant: row}).Valid() {
			out[id] = row
		}
	}
	return out, nil
}
