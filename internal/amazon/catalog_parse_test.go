package amazon

import (
	"slices"
	"strings"
	"testing"

	"github.com/PuerkitoBio/goquery"
)

const productHTML = `<input id="ASIN" value="B0DMVWX71C"><h1 id="productTitle"> Test &amp; Co </h1>`

func parseHTML(t *testing.T, body string) (Product, error) {
	t.Helper()
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	return parseCatalog(doc, Item{ASIN: "B0DMVWX71C"})
}

func TestProductHTML(t *testing.T) {
	p, err := parseHTML(t, productHTML+`
		<img id="landingImage" data-old-hires="https://other.example/x" src="https://m.media-amazon.com/images/I/x.png?extra">
		<button id="gestalt-popover-button-announce">Customize now</button>
		<select id="quantity"><option value="1">1</option><option disabled value="2">2</option>
			<option value="10">10</option><option value="11">11</option></select>
		<span class="priceToPay"><span class="a-offscreen">$99.00</span></span>
		<div id="corePrice_feature_div"><span class="priceToPay"><span class="a-offscreen">$25.00</span></span></div>
		<script>P.register('twister-js-init-dpx-data', function(){
			return {"dimensionValuesDisplayData":{"B0DMVWX71C":["M","Blue }, ] \"sky\""],"B000ABC123":["L","Red"],"B000DEF456":[null,"Blue"]},
			"dimensions":["size_name","color_name"]};
		});</script>`)
	if err != nil {
		t.Fatal(err)
	}
	if p.ASIN != "B0DMVWX71C" || p.Title != "Test & Co" || p.Price != "$25.00" || !p.Customizable || !slices.Equal(p.Images, []string{"https://m.media-amazon.com/images/I/x.png"}) || !slices.Equal(p.Quantities, []int{1, 10}) {
		t.Fatalf("%+v", p)
	}
	if len(p.Variants) != 2 || p.Variants["B0DMVWX71C"]["color_name"] != `Blue }, ] "sky"` || p.Variants["B000ABC123"]["size_name"] != "L" {
		t.Fatalf("%+v", p.Variants)
	}
}

func TestNoOffer(t *testing.T) {
	p, err := parseHTML(t, productHTML+`<span class="a-price"><span class="a-offscreen">$5.00</span></span>`)
	if err != nil || p.Price != "" || p.Variants != nil {
		t.Fatalf("%+v %v", p, err)
	}
}

func TestUnverifiedProduct(t *testing.T) {
	const open = `<script id="twister-js-init-dpx-data">{`
	const rows = `"dimensionValuesDisplayData":{"B0DMVWX71C":["M"]}`
	const dims = `"dimensions":["size"]`
	const valid = open + dims + "," + rows + "}</script>"
	for name, body := range map[string]string{
		"computed variants":    productHTML + open + dims + ".reverse()," + rows + "}</script>",
		"interstitial":         `<button>Continue shopping</button>`,
		"wrong product":        strings.Replace(productHTML, "B0DMVWX71C", "B000ABC123", 1),
		"conflicting scripts":  productHTML + valid + valid,
		"duplicate ASIN":       productHTML + open + dims + `,"dimensionValuesDisplayData":{"B0DMVWX71C":["M"],"B0DMVWX71C":["L"]}}</script>`,
		"unrelated dimensions": productHTML + open + `"other":{` + dims + "}," + rows + "}</script>",
		"duplicate dimensions": productHTML + open + `"dimensions":["size","size"],` + rows + "}</script>",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseHTML(t, body); err == nil {
				t.Fatal("accepted ambiguous product")
			}
		})
	}
}

func TestCatalogReadiness(t *testing.T) {
	const form = `<form><input name="ASIN" type="hidden" value="B0DMVWX71C"><button id="add-to-cart-button">Add</button></form>`
	for _, tt := range []struct {
		name, html          string
		ready, customizable bool
	}{
		{"standard", form, true, false},
		{"missing", "", false, false},
		{"reset", strings.Replace(form, "<button", `<button type="reset"`, 1), false, false},
		{"submit input", strings.Replace(form, `<button id="add-to-cart-button">Add</button>`, `<input type="submit" id="add-to-cart-button">`, 1), true, false},
		{"disabled ASIN", strings.Replace(form, "<input", "<input disabled", 1), false, false},
		{"other ASIN", strings.Replace(form, "B0DMVWX71C", "B000ABC123", 1), false, false},
		{"disabled", strings.Replace(form, "<button", "<button disabled", 1), false, false},
		{"wrong form", strings.Replace(form, "<button", `<button form="other"`, 1), false, false},
		{"hidden ancestor", "<div hidden>" + form + "</div>", false, false},
		{"hidden style", `<div style="display: NONE !important;">` + form + "</div>", false, false},
		{"hidden class", `<div class="aok-hidden">` + form + "</div>", false, false},
		{"aria disabled", `<div aria-disabled="true">` + form + "</div>", false, false},
		{"customizable", form + `<button id="gestalt-popover-button-announce">Customize now</button>`, false, true},
		{"delayed customization", `<span class="a-button aok-hidden"><span><button id="gestalt-popover-button-announce">Customize now</button></span></span>`, false, true},
		{"hidden custom", form + `<button hidden id="gestalt-popover-button-announce">Customize now</button>`, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p, err := parseHTML(t, productHTML+tt.html)
			if err != nil || p.Ready != tt.ready || p.Customizable != tt.customizable || (p.Unsupported != "") != (!tt.ready && !tt.customizable) {
				t.Fatalf("%+v %v", p, err)
			}
		})
	}
}

func TestCatalogRequestedVariant(t *testing.T) {
	doc, err := goquery.NewDocumentFromReader(strings.NewReader(productHTML + `
	<script id="twister-js-init-dpx-data">{"dimensions":["size","color"],"dimensionValuesDisplayData":{"B0DMVWX71C":["M","Blue"],"B000ABC123":["L","Red"]}}</script>`))
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name    string
		variant map[string]string
		valid   bool
	}{
		{"matching", map[string]string{"color": "Blue", "size": "M"}, true},
		{"incomplete", map[string]string{"size": "M"}, false},
		{"other ASIN", map[string]string{"color": "Red", "size": "L"}, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseCatalog(doc, Item{ASIN: "B0DMVWX71C", Variant: tt.variant})
			if (err == nil) != tt.valid {
				t.Fatalf("error %v", err)
			}
		})
	}
}
