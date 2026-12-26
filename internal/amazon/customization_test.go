package amazon

import (
	"io"
	"net/http"
	"testing"
)

func TestCustomizationWaitsForFormAndSelection(t *testing.T) {
	const form = `<!doctype html><body><template>
<div class="gc-component gc-OptionChooserComponent">
  <span class="gc-component-label">Style</span>
  <button class="gc-toggle-list-toggle-button" onclick="requestAnimationFrame(()=>second.hidden=false)">See all</button>
  <button role="radio" aria-checked="true" aria-disabled="true" id="first"><span class="gc-swatch-label">Plain</span></button>
  <button role="radio" aria-checked="false" hidden id="second" onclick="requestAnimationFrame(()=>requestAnimationFrame(()=>{
    first.setAttribute('aria-checked','false')
    second.setAttribute('aria-checked','true')
  }))"><span class="gc-swatch-label">Bold</span></button>
</div>
<button role="combobox">Quantity: 1</button>
<button data-testid="gc-add-to-cart-button" onclick="requestAnimationFrame(()=>this.dataset.testid='gc-add-another-button-go-to-cart')">Add to cart</button>
</template><script>
window.addEventListener('load',()=>requestAnimationFrame(()=>document.body.append(document.querySelector('template').content)))
</script>`
	b := testBrowser(t)
	useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/customization/form" {
			io.WriteString(w, form)
			return
		}
		io.WriteString(w, customProduct)
	}))
	p := b.client.MustPage(b.origin + "/dp/B000ABC123")
	defer p.MustClose()
	item := Item{ASIN: "B000ABC123", Customization: map[string]string{"Style": "Bold"}, AcceptTerms: true}
	got, err := (session{browser: b, page: p}).configure(item, true)
	if err != nil || !got.Ready || len(got.Fields) != 1 || got.Fields[0].Selected != "Bold" || len(got.Fields[0].Values) != 1 || got.Fields[0].Values[0] != "Bold" {
		t.Fatalf("want the delayed Bold selection and a verified add, got %+v, %v", got, err)
	}
	p.MustNavigate(b.origin + "/dp/B000ABC123")
	item.Customization["Style"] = "Plain"
	if _, err := (session{browser: b, page: p}).configure(item, true); err == nil {
		t.Fatal("accepted disabled default")
	}
}
