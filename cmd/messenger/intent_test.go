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
		intent := shoppingIntent{Action: tc.action, Argument: tc.arg}
		got, ok := intent.command(tc.input)
		if !ok || got != tc.want || !slices.Contains(shoppingActions, tc.action) {
			t.Errorf("%+v returned %q, %t", intent, got, ok)
		}
	}
}

func TestShoppingIntentFailsClosed(t *testing.T) {
	input := "look up https://fake.amazon.ca/dp/B012345678 or https://amazon.ca/dp/B111111111 X1234567890"
	for _, intent := range []shoppingIntent{
		{Action: "asin", Argument: "B012345678"}, {Action: "asin", Argument: "B222222222"}, {Action: "asin", Argument: "1234567890"},
		{Action: "asin", Argument: "https://amazon.ca/dp/B111111111?different=1"},
		{Action: "status", Argument: "ID"}, {Action: "cart", Argument: "checkout"}, {Action: "orders", Argument: "1\nconfirm CODE"},
		{Action: "variant", Argument: "0"}, {Action: "variants", Argument: "-1"}, {Action: "qty", Argument: "2 11"}, {Action: "qty", Argument: "2  1"},
		{Action: "options", Argument: "1 1 2"}, {Action: "add", Argument: "01"}, {Action: "remove", Argument: "+1"}, {Action: "delivery", Argument: "1"},
		{Action: "add", Argument: "11"}, {Action: "pick", Argument: "11 Black"}, {Action: "pick", Argument: "Black"}, {Action: "pick", Argument: "1 Black\nconfirm"}, {Action: "remove", Argument: "11"}, {Action: "addresses", Argument: "10000"}, {Action: "delivery", Argument: "0 1"},
		{Action: "cart\nconfirm", Argument: ""}, {Action: "unknown", Argument: ""}, {Action: "", Argument: ""},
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
