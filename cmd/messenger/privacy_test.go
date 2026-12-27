package main

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func testVault() *vault {
	v := &vault{loaded: true, card: "4321"}
	v.learn(order{Quote: &quote{}, selection: selection{Address: "Rosa Delacruz 123 White Street Unit 4 Toronto ON M1K 5J3"}},
		order{Matches: []string{"Rosa Delacruz 9 Oak Ave Ottawa ON"}})
	return v
}

func TestPrivateDetailsAreMasked(t *testing.T) {
	for text, secrets := range map[string][]string{
		"send it to rosa please":                         {"rosa"},
		"kang ROSA lang, sa Toronto":                     {"ROSA", "Toronto"},
		"to 123 white street":                            {"123", "white"},
		"send it to benny santos instead":                {"benny", "santos"},
		"para kay Tita Baby Reyes ni":                    {"Baby", "Reyes"},
		"ship 2 to my friend jojo":                       {"jojo"},
		"my email is a.b+c@mail.example.com":             {"mail.example"},
		"call me at (416) 555-0199 or 647.555.0123":      {"555", "0199", "0123"},
		"my card is 4111 1111 1111 1111":                 {"4111", "1111"},
		"the card ending 4321":                           {"4321"},
		"new address 77 maple ridge road apt 5, l4c 1a1": {"77", "maple", "apt 5", "l4c"},
		"ROSA’S place, or rosa's":                        {"ROSA", "rosa"},
		"this is for benny":                              {"benny"},
		"two for me and one for benny":                   {"benny"},
		"find me at fb.com/benny.santos":                 {"benny"},
		"benny (at) mail.com":                            {"benny", "mail"},
		"regalo ni Benny":                                {"Benny"},
		"I'm Benny Santos":                               {"Benny", "Santos"},
		"message me @benny.s":                            {"benny"},
		"born 1990-04-12 or 4/12/1990":                   {"1990"},
		"45 Elm Way":                                     {"45", "Elm"},
		"order 701-1234567-1234567":                      {"1234567"},
	} {
		v := testVault()
		got := v.mask(text)
		for _, secret := range secrets {
			if strings.Contains(got, secret) {
				t.Errorf("%q sent as %q", text, got)
			}
		}
		if back := v.reveal(got); back != text {
			t.Errorf("%q came back as %q", text, back)
		}
	}
}

func TestShoppingWordsStayReadable(t *testing.T) {
	for _, text := range []string{
		"2 white ones, large", "how much was all these?", "send it to the same address as last time", "send 2 to my place",
		"what did I order on 2026-12-20", "can you send it to me tomorrow", "is it 100% cotton", "make it 3 instead", "ship it to mama",
		"padala sa balay", "$1299.99 is a lot", "ASIN B000000001 and B012345678", "just the december ones", "salamat rem",
		"is this for free", "I'm looking for socks", "it's for my dog",
	} {
		if got := testVault().mask(text); got != text {
			t.Errorf("%q became %q", text, got)
		}
	}
}

func TestWholeAnswersAreHidden(t *testing.T) {
	c := &conversation{step: askAddress, product: productSelection{Product: product{Variants: map[string]map[string]string{"A": {"color": "Teal"}}}}}
	for text, hidden := range map[string]bool{
		"benny santos": true, "45 oak": true, "Zamboanga": true,
		"same as before": false, "yes": false, "2 pls": false, "make it 3": false, "teal": false, "where can it go?": false,
	} {
		c.vault = vault{}
		if got := c.outgoing(text); (got == "[private 1]") != hidden {
			t.Errorf("%q sent as %q", text, got)
		}
	}
	c = &conversation{product: productSelection{Item: item{AcceptTerms: true}, Product: product{Fields: []productField{{Label: "Name", Type: "text"}}}}}
	if got := c.outgoing("Benny Jr"); got != "[private 1]" {
		t.Errorf("engraving sent as %q", got)
	}
}

// Everything the provider gets in a whole purchase, including its own echoes.
func TestProviderNeverSeesPrivateDetails(t *testing.T) {
	a, m := newModel(t)
	c := shirtChat(t)
	shop := c.client.Transport
	sent := ""
	c.client = newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		switch {
		case r.URL.Host == "a.co":
			resp := eventPage("")
			resp.StatusCode = 301
			resp.Header = http.Header{"Location": []string{"https://www.amazon.ca/dp/B000000001"}}
			return resp, nil
		case r.URL.Path == "/v1/orders" && r.Method == "GET":
			return eventPage(`{"orders":[{"id":"one","status":"delivered","address":"Rosa Delacruz 123 White St","quote":{"id":"q"},"items":[{"asin":"B000000005","quantity":1,"customization":{"Name":"Pepito"}}]}]}`), nil
		case r.URL.Path == "/v1/capabilities":
			return eventPage(liveCaps), nil
		case r.URL.Path == "/v1/orders":
			data := make([]byte, 1000)
			n, _ := r.Body.Read(data)
			sent = string(data[:n])
			return eventPage(quotingJSON), nil
		}
		return shop.RoundTrip(r)
	}))
	c.agent, c.noticed, c.db, c.sender = a, true, trackingDB(t, ":memory:"), "123"
	c.vault = vault{}
	c.remember(t.Context(), "Member wrote: call rosa at 416-555-0199 about https://a.co/d/SeCrEt1")
	m.replies = []string{uses("look_up_products", `{"products":["[link 1]"]}`), uses("add_listed", `{"quantities":[0,1]}`), uses("get_orders", `{}`), uses("search_notes", `{"search":"call"}`), says("Same as last time, [address 1]?")}
	if got := c.handle(t.Context(), "for rosa https://a.co/d/SeCrEt1", "1"); got != "Same as last time, Rosa Delacruz 123 White St?" {
		t.Fatal(got)
	}
	m.replies = []string{uses("set_address", `{"address":"[private 3]"}`), says("Off to [private 3]!")}
	c.step = askAddress
	private := len(c.vault.hidden) + 1
	for i := range m.replies {
		m.replies[i] = strings.ReplaceAll(m.replies[i], "[private 3]", "[private "+string(rune('0'+private))+"]")
	}
	if got := c.handle(t.Context(), "Benny Santos", "2"); got != "Off to Benny Santos!" || !strings.Contains(sent, `"address":"Benny Santos"`) {
		t.Fatalf("%q after ordering %s, %+v, %s", got, sent, c.draft, m.last()[strings.Index(m.last(), "[State]"):])
	}
	m.replies = []string{says("ok")}
	c.handle(t.Context(), "nice", "3")
	for _, request := range m.requests {
		for _, secret := range []string{"rosa", "delacruz", "white st", "secret1", "pepito", "555", "benny", "santos"} {
			if strings.Contains(strings.ToLower(request), secret) {
				t.Errorf("provider got %q in %s", secret, request[strings.Index(request, "[State]"):])
			}
		}
	}
}

func TestNothingIsSentBeforeAddressesAreKnown(t *testing.T) {
	a, m := newModel(t)
	client := newCatalogClient(catalogTransport(func(*http.Request) (*http.Response, error) {
		resp := eventPage("")
		resp.StatusCode = 503
		return resp, nil
	}))
	c := &conversation{agent: a, client: client, token: "member", noticed: true}
	if got := c.handle(t.Context(), "send it to rosa", "1"); got != agentUnavailable || len(m.requests) != 0 {
		t.Fatalf("%q after %d requests", got, len(m.requests))
	}
}

func TestNamesPointToTheirAddress(t *testing.T) {
	v := testVault()
	masked := v.mask("send it to rosa or to benny")
	if got := v.fits(masked); !strings.Contains(got, "is part of [address 1], [address 2] and") || strings.Count(got, "[App]") != 1 || strings.Contains(got, "osa") || v.only(masked) != "" {
		t.Fatal(got)
	}
	if got := v.only(v.mask("the ottawa one")); got != v.places[1] {
		t.Fatal(got)
	}
	if got := v.fits("no names"); got != "" {
		t.Fatal(got)
	}
}

func TestNamedAddressBeatsTheSuggestion(t *testing.T) {
	a, m := newModel(t)
	posted := false
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		posted = posted || r.Method == "POST"
		if r.URL.Path == "/v1/capabilities" {
			return eventPage(liveCaps), nil
		}
		return eventPage(twoOrders), nil
	}))
	c := &conversation{agent: a, client: client, token: "member", noticed: true, assumed: true,
		draft: selection{Address: "Pat 1 Main", Items: []line{{item{ASIN: "B012345678"}, 1}}}}
	m.replies = []string{uses("get_total", `{}`), says("To [private 1], right?")}
	if got := c.handle(t.Context(), "yes to lee", "1"); posted || got != "To lee, right?" || !strings.Contains(m.last(), "fits [address 2]") {
		t.Fatalf("posted %t: %q", posted, got)
	}
}

func TestAccentsDoNotMatter(t *testing.T) {
	v := &vault{}
	v.learn(order{Matches: []string{"Ana Dela Peña 5 Pine Road"}})
	if got := v.mask("dela pena"); got != "[private 1]" || v.only(got) != v.places[0] {
		t.Fatal(got)
	}
}

func TestLongChatsStayBounded(t *testing.T) {
	a := newShoppingAgent("key", "")
	a.client.Transport = catalogTransport(func(*http.Request) (*http.Response, error) { return eventPage(says("ok")), nil })
	c := &conversation{agent: a, token: "member", noticed: true, vault: vault{loaded: true}, draft: selection{Address: "Hidden Lane"}}
	for i := range 3 * maxHidden {
		c.handle(t.Context(), fmt.Sprintf("mail me at user%d@example.com or https://x.example/%d", i, i), "id")
		if n := len(c.vault.hidden) + len(c.vault.links); n > maxHidden+3 || c.history.size() > maxBytes+1000 {
			t.Fatalf("%d hidden values and %d bytes after %d messages", n, c.history.size(), i)
		}
		if strings.Contains(c.vault.redact(c.state()), "Hidden Lane") {
			t.Fatal("typed address exposed after a reset")
		}
	}
}
