package amazon

import (
	"io"
	"net/http"
	"testing"
)

func TestAddDeclinesProtectionPlan(t *testing.T) {
	const page = `<!doctype html><span id="nav-cart-count">2</span>
<form><input name="ASIN" type="hidden" value="B000ABC123"><button id="add-to-cart-button" type="button">Add</button></form>
<div id="sheet" hidden>
<span id="attachSiNoCoverage"><input type="submit"></span>
<span id="attachSiAddCoverage"><input type="submit"></span></div>
<script>
const count=document.querySelector('#nav-cart-count'), sheet=document.querySelector('#sheet')
window.declined=0
window.bought=0
document.querySelector('#add-to-cart-button').onclick=()=>setTimeout(()=>{sheet.hidden=false},50)
document.querySelector('#attachSiAddCoverage input').onclick=()=>window.bought++
document.querySelector('#attachSiNoCoverage input').onclick=()=>{
    window.declined++
    count.dataset.pending='1'
    setTimeout(()=>{count.innerText='3'},100)
}
</script>`
	b := testBrowser(t)
	useOrigin(t, b, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, page) }))
	p := b.client.MustPage(b.origin + "/dp/B000ABC123")
	defer p.MustClose()
	s := session{browser: b, page: p}
	if err := s.addItem(Item{ASIN: "B000ABC123"}); err != nil {
		t.Fatal(err)
	}
	if got := p.MustEval(`() => window.declined + " " + window.bought`).Str(); got != "1 0" {
		t.Fatalf("declined and bought %s", got)
	}
}
