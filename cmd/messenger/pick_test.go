package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

const shirtVariants = `"variants":{"B000000001":{"color_name":"Black","size_name":"Large"},"B000000002":{"color_name":"Black","size_name":"Small"},"B000000003":{"color_name":"Navy Blue","size_name":"Small"},"B000000004":{"color_name":"Sky Blue","size_name":"Small"},"B000000005":{"color_name":"White","size_name":"Large"}}`

func shirtChat(t *testing.T) *conversation {
	t.Helper()
	client := newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path == "/v1/orders" {
			return eventPage(`{"orders":[]}`), nil
		}
		if r.URL.Path == "/v1/capabilities" {
			return eventPage(`{}`), nil
		}
		var request item
		if r.URL.Path != "/v1/products/options" || json.NewDecoder(r.Body).Decode(&request) != nil {
			t.Errorf("unexpected request to %s", r.URL.Path)
		}
		return eventPage(`{"asin":"` + request.ASIN + `","title":"Shirt","price":"$10","ready":true,` + shirtVariants + `}`), nil
	}))
	c := &conversation{client: client, token: "member", lang: cebuano, fixed: true}
	c.handle(t.Context(), "https://www.amazon.ca/dp/B000000005", "link")
	if c.step != askQuantity {
		t.Fatal("product not ready")
	}
	return c
}

func TestPickPlainAnswers(t *testing.T) {
	for _, tc := range []struct {
		input, asin string
		quantity    int
	}{
		{"isa ka black lang", "B000000001", 1},
		{"1 black", "B000000001", 1},
		{"Black, 2 pcs", "B000000001", 2},
		{"duha ka black small", "B000000002", 2},
		{"3 white", "B000000005", 3},
		{"black lang", "B000000001", 0},
	} {
		c := shirtChat(t)
		got := c.handle(t.Context(), tc.input, "id")
		if c.product.Item.ASIN != tc.asin {
			t.Errorf("%q selected %s: %q", tc.input, c.product.Item.ASIN, got)
		}
		if tc.quantity == 0 {
			if len(c.draft.Items) != 0 || c.step != askQuantity {
				t.Errorf("%q did not ask for a quantity: %q", tc.input, got)
			}
			continue
		}
		if len(c.draft.Items) != 1 || c.draft.Items[0].ASIN != tc.asin || c.draft.Items[0].Quantity != tc.quantity {
			t.Errorf("%q gave cart %+v: %q", tc.input, c.draft.Items, got)
		}
	}
}

func TestPickAsksWhenSeveralFit(t *testing.T) {
	c := shirtChat(t)
	got := c.pick(t.Context(), 1, []string{"blue"})
	if !strings.Contains(got, "3. Navy Blue, Small\n4. Sky Blue, Small") || strings.Contains(got, "Black") || c.step != askChoice || len(c.draft.Items) != 0 {
		t.Fatalf("got %q", got)
	}
	c.handle(t.Context(), "4", "id")
	if c.product.Item.ASIN != "B000000004" || len(c.draft.Items) != 1 || c.draft.Items[0].Quantity != 1 {
		t.Fatal("number did not add the listed choice with the quantity already given")
	}
	if got = c.pick(t.Context(), 1, []string{"purple"}); !strings.Contains(got, "Wala koy makita") || len(c.draft.Items) != 1 {
		t.Fatalf("unknown choice gave %q", got)
	}
}

func TestAgentPicksFromContext(t *testing.T) {
	c := shirtChat(t)
	c.agent = newShoppingAgent("primary", "")
	reply := toolCall("amazon_share", `{"action":"pick","argument":"1 Black | Small"}`)
	c.agent.client.Transport = catalogTransport(func(r *http.Request) (*http.Response, error) {
		data, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(data), "Navy Blue") || !strings.Contains(string(data), "Current question: quantity") {
			t.Error("model did not get the question and choices")
		}
		return toolReply(reply), nil
	})
	c.handle(t.Context(), "yung itim na maliit, isa", "id")
	if len(c.draft.Items) != 1 || c.draft.Items[0].ASIN != "B000000002" {
		t.Fatalf("cart %+v", c.draft.Items)
	}

	reply = ""
	c.showProduct()
	if got := c.handle(t.Context(), "hmm kana bitaw", "id"); !strings.Contains(got, "CHOICES") {
		t.Fatalf("unclear answer gave %q", got)
	}
}
