package amazon

import (
	"errors"
	"io"
	"net/http"
	"slices"
	"testing"
)

func TestProductVariants(t *testing.T) {
	const page = `<!doctype html><form><input name="ASIN" value="B000ABC123"><button id="add-to-cart-button">Add</button></form>`
	const swatch = `<ul><li><img class="swatch-image" alt="Blue" src="https://m.media-amazon.com/images/I/blue._SS64_.jpg"></li><li><img class="swatch-image" alt="Blue" src="https://example.com/images/I/bad.jpg"></li></ul>`
	const open = `<script type="text/plain">P.register('twister-js-init-dpx-data', function(){var dataToReturn = {`
	const close = `}; return dataToReturn; });</script>`
	const dims = `"dimensions":["size_name","color_name"]`
	const rows = `"dimensionValuesDisplayData":{"B000ABC123":["Small","Blue"]}`
	const valid = open + dims + "," + rows + `,"other":true` + close
	for _, tt := range []struct{ name, script, colour string }{
		{"compact", valid, "Blue"},
		{"multiline", open + `"other": "a" + "b",
 "dimensionValuesDisplayData": {
 "B000ABC123":["Small","Blue }, ] \"sky\""]
 },
 "dimensions":[
 "size_name","color_name"
 ]` + close, `Blue }, ] "sky"`},
		{"last property", open + dims + "," + rows + close, "Blue"},
		{"data script", `<script type="application/json" id="twister-js-init-dpx-data">{` + dims + "," + rows + `}</script>`, "Blue"},
		{"conflicting scripts", valid + open + dims + `,"dimensionValuesDisplayData":{"B000ABC123":["Small","Red"]}` + close, ""},
		{"unrelated dimensions", open + `"other":{` + dims + `},` + rows + `,"end":true` + close, ""},
		{"duplicate keys", open + dims + "," + rows + "," + rows + close, ""},
		{"overwritten rows", open + dims + "," + rows + `,"dimensionValuesDisplayData":null` + close, ""},
		{"duplicate ASIN", open + dims + `,"dimensionValuesDisplayData":{"B000ABC123":["Small","Red"],"B000ABC123":["Small","Blue"]}, "end":true` + close, ""},
		{"duplicate dimensions", open + `"dimensions":["size_name","size_name","color_name"],"dimensionValuesDisplayData":{"B000ABC123":["Large","Small","Blue"]}` + close, ""},
		{"broken row", open + dims + `,"dimensionValuesDisplayData":{"B000ABC123":["Small"]}` + close, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			b := testBrowser(t)
			useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, page+tt.script+swatch) }))
			p := b.client.MustPage(b.origin + "/dp/B000ABC123")
			defer p.MustClose()
			item := Item{ASIN: "B000ABC123", Variant: map[string]string{"size_name": "Small", "color_name": "Blue"}}
			if tt.colour != "" {
				item.Variant["color_name"] = tt.colour
			}
			got, err := (session{browser: b, page: p}).configure(item, false)
			if tt.colour == "" {
				if !errors.Is(err, errConfigureVerification) {
					t.Fatalf("want verification failure, got %+v, %v", got, err)
				}
			} else if err != nil || !got.Ready || got.Variants[item.ASIN]["color_name"] != tt.colour {
				t.Fatalf("got %+v, %v", got, err)
			} else if want := "https://m.media-amazon.com/images/I/blue.jpg"; tt.colour == "Blue" && got.VariantImages[item.ASIN] != want {
				t.Fatalf("got variant photos %v, want %s", got.VariantImages, want)
			}
		})
	}
}

func TestProductDetails(t *testing.T) {
	const page = `<!doctype html>
<input id="ASIN" value="B000ABC123"><button id="add-to-cart-button">Add</button>
<select id="quantity"><option>1</option><option disabled>2</option><option>3</option><option>11</option></select>
<a id="bylineInfo">Visit the Hat Store</a>
<div id="wayfinding-breadcrumbs_feature_div"><a>Clothing</a> &gt; <a>Hats</a></div>
<img id="landingImage" data-old-hires="https://m.media-amazon.com/images/I/hat.jpg?ref=private">
<div id="altImages"><div class="imageThumbnail"><img data-old-hires="https://m.media-amazon.com.example/images/I/bad.jpg"></div></div>
<div id="acrPopover"><span class="a-icon-alt">4.5 out of 5 stars</span></div>
<span id="acrCustomerReviewText">1,234 ratings</span>
<div id="feature-bullets"><ul><li><span class="a-list-item">Washable</span></li></ul></div>
<div id="productDescription">A blue hat</div>
<table id="productOverview_feature_div"><tr><td>Fabric</td><td>Cotton</td></tr></table>
<table id="productDetails_techSpec_section_1"><tr><th>Weight</th><td>100 g</td></tr></table>
<div id="availability">In stock <span>{"loggedIn":false}</span></div>
<a id="sellerProfileTriggerId">Hat Co</a>
<div id="fulfillerInfoFeature_feature_div"><span class="offer-display-feature-text-message">Amazon</span></div>
<div id="mir-layout-DELIVERY_BLOCK-slot-PRIMARY_DELIVERY_MESSAGE_LARGE">Free delivery Friday</div>
<div id="returnsInfoFeature_feature_div"><span class="offer-display-feature-text-message">30 days</span></div>
<div class="priceToPay"><span class="a-offscreen">$0.01</span></div>`
	const offer = `<div id="corePriceDisplay_desktop_feature_div">
<div class="priceToPay"><span class="a-offscreen">$1,234.05</span></div>
<div class="basisPrice"><span class="a-offscreen">$1,300.00</span></div></div>`
	b := testBrowser(t)
	useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, page)
		switch r.URL.Path {
		case "/offer":
			io.WriteString(w, offer)
		case "/disabled":
			io.WriteString(w, `<script>document.querySelector('#add-to-cart-button').disabled=true</script>`)
		case "/apex":
			io.WriteString(w, `<div id="corePrice_feature_div"><span class="a-price apex-pricetopay-value"><span class="a-offscreen">$22.67</span></span></div>
<div id="corePriceDisplay_desktop_feature_div"><span class="a-price priceToPay apex-pricetopay-value"><span class="a-offscreen"> </span><span aria-hidden="true">$22.67</span></span>
<span class="a-price apex-basisprice-value"><span class="a-offscreen">$27.99</span></span></div>`)
		case "/range":
			io.WriteString(w, `<span id="priceblock_ourprice">$8.99 - $9.99</span>`)
		}
	}))
	for _, path := range []string{"/offer", "/apex", "/range", "/missing", "/disabled"} {
		p := b.client.MustPage(b.origin + path)
		got, err := (session{browser: b, page: p}).configure(Item{ASIN: "B000ABC123"}, false)
		p.MustClose()
		if err != nil || got.Ready != (path != "/disabled") || !slices.Equal(got.Quantities, []int{1, 3}) || got.Byline != "Visit the Hat Store" || !slices.Equal(got.Categories, []string{"Clothing", "Hats"}) ||
			!slices.Equal(got.Images, []string{"https://m.media-amazon.com/images/I/hat.jpg"}) || got.Rating != 4.5 || got.RatingCount != 1234 ||
			!slices.Equal(got.Features, []string{"Washable"}) || got.Description != "A blue hat" || got.Specifications["Fabric"] != "Cotton" ||
			got.Specifications["Weight"] != "100 g" || got.Availability != "In stock" || got.Seller != "Hat Co" || got.ShipsFrom != "Amazon" ||
			got.Delivery != "Free delivery Friday" || got.Returns != "30 days" {
			t.Fatalf("%s got %+v, %v", path, got, err)
		}
		switch path {
		case "/offer":
			if got.Price != "$1,234.05" || got.PriceCents == nil || *got.PriceCents != 123405 || got.ListPrice != "$1,300.00" {
				t.Fatalf("offer got %+v", got)
			}
		case "/apex":
			if got.Price != "$22.67" || got.PriceCents == nil || *got.PriceCents != 2267 {
				t.Fatalf("apex got %+v", got)
			}
		case "/range":
			if got.Price != "$8.99 - $9.99" || got.PriceCents != nil {
				t.Fatalf("range got %+v", got)
			}
		case "/missing":
			if got.Price != "" || got.PriceCents != nil {
				t.Fatalf("missing got %+v", got)
			}
		}
	}
}
