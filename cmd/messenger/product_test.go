package main

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

func productClient(t *testing.T, replies ...string) *http.Client {
	t.Helper()
	return newCatalogClient(catalogTransport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		var body any
		if r.Method != http.MethodPost || r.URL.Path != "/v1/products/options" ||
			r.Header.Get("Authorization") != "Bearer member" || json.NewDecoder(r.Body).Decode(&body) != nil ||
			len(replies) < 2 {
			t.Fatal("unexpected product request")
		}
		got, _ := json.Marshal(body)
		if string(got) != replies[0] {
			t.Fatalf("product request %s, want %s", got, replies[0])
		}
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(replies[1]))}
		replies = replies[2:]
		return resp, nil
	}))
}

func TestProductVariants(t *testing.T) {
	const variants = `"variants":{"B012345679":{"size_name":"Small","color_name":"Blue"},"B012345678":{"size_name":"Large","color_name":"Green"}}`
	client := productClient(t,
		`{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Hat","ready":true,`+variants+`}`,
		`{"asin":"B012345679","variant":{"color_name":"Blue","size_name":"Small"}}`, `{"asin":"B012345679","title":"Blue hat","price":"$14","ready":true,"quantities":[1,3],`+variants+`}`,
		`{"asin":"B012345678"}`, `{"asin":"B012345679","title":"Different product","ready":true}`,
	)
	var s productSelection
	for _, test := range []struct{ cmd, want string }{
		{"asin B012345678", "color Green, size Large"},
		{"variants", "2. B012345679 color Blue, size Small"},
		{"variant 0", "valid numbers"},
		{"variant 2", "Blue hat\n$14"},
		{"product", "add N"},
	} {
		if got, handled := s.handle(t.Context(), client, "member", test.cmd); !handled || !strings.Contains(got, test.want) {
			t.Fatalf("%q gave %q", test.cmd, got)
		}
	}
	if s.Item.ASIN != "B012345679" || s.check(3) != "" || s.check(2) == "" || s.check(11) == "" {
		t.Fatal("invalid selection or quantity handling")
	}
	s.handle(t.Context(), client, "member", "asin B012345678")
	if s.check(1) == "" {
		t.Fatal("stale selection available after a failed lookup")
	}
}

func TestProductCustomization(t *testing.T) {
	const hat = `"asin":"B012345678","title":"Custom hat","customizable":true`
	const choices = `"fields":[{"label":"Color","type":"choice","values":["Red","Royal Blue"],"selected":"Red"},{"label":"Name","type":"text","max_length":4,"required":true}]`
	client := productClient(t,
		`{"asin":"B012345678"}`, `{`+hat+`}`,
		`{"accept_customization_terms":true,"asin":"B012345678"}`, `{`+hat+`,`+choices+`}`,
		`{"accept_customization_terms":true,"asin":"B012345678","customization":{"Color":"Red"}}`, `{`+hat+`,`+choices+`}`,
		`{"accept_customization_terms":true,"asin":"B012345678","customization":{"Color":"Red","Name":"Zoë"}}`, `{`+hat+`,`+choices+`,"ready":true}`,
		`{"accept_customization_terms":true,"asin":"B012345678","customization":{"Color":"Royal Blue"}}`, `{`+hat+`,"unsupported":"file uploads"}`,
	)
	var s productSelection
	for _, test := range []struct {
		cmd, want string
		ready     bool
	}{
		{"https://amazon.ca/dp/B012345678", "accept terms", false},
		{"set 1 Red", "customization fields", false},
		{"accept terms", "suggested Red", false},
		{"options 1", "Royal Blue", false},
		{"set 1 Blue", "Check the value", false},
		{"set 1 Red", "Color = Red", false},
		{"set 2 TooLong", "Check the value", false},
		{"set 2 Zoë", "buy N", true},
		{"set 1 Royal Blue", "file uploads", false},
	} {
		got, handled := s.handle(t.Context(), client, "member", test.cmd)
		if !handled || !strings.Contains(got, test.want) || (s.check(1) == "") != test.ready {
			t.Fatalf("%q gave %q", test.cmd, got)
		}
	}
}

func TestProductPagination(t *testing.T) {
	const id = "B012345678"
	client := productClient(t, `{"asin":"B012345678"}`, `{"asin":"B012345678","title":"Shirt","variants":{"B000000009":{},"B000000008":{},"B000000007":{},"B000000006":{},"B000000005":{},"B000000004":{},"B000000003":{},"B000000002":{},"B000000001":{}}}`)
	var s productSelection
	if _, handled := s.handle(t.Context(), client, "", "asin "+id); handled {
		t.Fatal("lookup without credentials")
	}
	s.handle(t.Context(), client, "member", "asin "+id)
	for cmd, want := range map[string]string{"variants": "variants 2", "variants 2": "9. B000000009", "variants 3": "isn't available"} {
		if got, _ := s.handle(t.Context(), client, "member", cmd); !strings.Contains(got, want) {
			t.Errorf("%q gave %q", cmd, got)
		}
	}
}
