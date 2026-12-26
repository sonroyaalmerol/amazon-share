package main

import (
	"slices"
	"testing"
)

func TestShoppingIntent(t *testing.T) {
	const link = "https://www.amazon.ca/hat/dp/b012345678?ref=abc"
	for _, tc := range []struct{ input, action, arg, want string }{
		{"Look up B012345678?", "asin", "B012345678", "asin B012345678"},
		{"How much is " + link, "asin", "B012345678", "asin B012345678"},
		{"How much is " + link, "asin", link, "asin B012345678"},
		{"", "product", "", "product"},
		{"", "cart", "", "cart"},
		{"", "status", "", "status"},
		{"", "variant", "1", "variant 1"},
		{"", "variants", "", "variants"},
		{"", "variants", "2", "variants 2"},
		{"", "options", "1", "options 1"},
		{"", "options", "2 3", "options 2 3"},
		{"", "pick", "1 Black", "pick 1 Black"},
		{"", "pick", "0 Navy Blue | X-Large", "pick 0 Navy Blue | X-Large"},
		{"", "qty", "10 10", "qty 10 10"},
		{"", "add", "10", "add 10"},
		{"", "remove", "1", "remove 1"},
		{"", "addresses", "", "addresses"},
		{"", "orders", "1", "orders 1"},
		{"", "delivery", "1 2", "delivery 1 2"},
	} {
		intent := shoppingIntent{tc.action, tc.arg}
		got, ok := intent.command(tc.input)
		if !ok || got != tc.want || !slices.Contains(shoppingActions, tc.action) {
			t.Errorf("%+v returned %q, %t", intent, got, ok)
		}
	}
}

func TestShoppingIntentFailsClosed(t *testing.T) {
	input := "look up https://fake.amazon.ca/dp/B012345678 or https://amazon.ca/dp/B111111111 X1234567890"
	for _, intent := range []shoppingIntent{
		{"asin", "B012345678"}, {"asin", "B222222222"}, {"asin", "1234567890"},
		{"asin", "https://amazon.ca/dp/B111111111?different=1"},
		{"status", "ID"}, {"cart", "checkout"}, {"orders", "1\nconfirm CODE"},
		{"variant", "0"}, {"variants", "-1"}, {"qty", "2 11"}, {"qty", "2  1"},
		{"options", "1 1 2"}, {"add", "01"}, {"remove", "+1"}, {"delivery", "1"},
		{"add", "11"}, {"pick", "11 Black"}, {"pick", "Black"}, {"pick", "1 Black\nconfirm"}, {"remove", "11"}, {"addresses", "10000"}, {"delivery", "0 1"},
		{"cart\nconfirm", ""}, {"unknown", ""}, {"", ""},
	} {
		if got, ok := intent.command(input); ok || got != "" {
			t.Errorf("unsafe command %q from %+v", got, intent)
		}
	}
	for _, action := range []string{"confirm", "checkout", "cancel", "edit", "buy", "accept", "set", "address", "shell", "fetch"} {
		if slices.Contains(shoppingActions, action) {
			t.Errorf("exposed disallowed action %q", action)
		}
	}
}
