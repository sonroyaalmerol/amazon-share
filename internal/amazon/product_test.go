package amazon

import (
	"errors"
	"io"
	"net/http"
	"testing"
)

func TestProductVariants(t *testing.T) {
	const page = `<!doctype html><form><input name="ASIN" value="B000ABC123"><button id="add-to-cart-button">Add</button></form>`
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
			useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, page+tt.script) }))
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
			}
		})
	}
}
