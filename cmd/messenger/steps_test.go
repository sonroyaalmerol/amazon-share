package main

import "testing"

func TestTypedAddress(t *testing.T) {
	for text, want := range map[string]bool{
		"Rosa": true, "sa balay ni Kim": true, "Kim Dela Cruz": true, "what about the blue one": false, "salamat": false, "katong pula na lang": false, "that one looks really nice": false, "123 Main St": true, "M1M 1M1": true,
		"oo": false, "sige na": false, "dili": false, "dili una": false, "1": false, "123": false, "duha": false, "cancel": false, "hello": false, "https://a.co/d/x": false, "asa man?": false, "chat on": false, "more": false,
	} {
		if typedAddress(text) != want {
			t.Errorf("%q treated as an address: %t", text, !want)
		}
	}
}

func TestCasualAnswers(t *testing.T) {
	for _, tc := range []struct {
		step        step
		input, want string
	}{
		{askQuantity, "duha lang", "add 2"},
		{askQuantity, "duha ka buok", "add 2"},
		{askQuantity, "Isa lang po.", "add 1"},
		{askQuantity, "3 please", "add 3"},
		{askPrice, "cge", "checkout"},
		{askPrice, "Sige na, go!", "checkout"},
		{askPrice, "oo lang", "checkout"},
		{askReview, "huwag na", "cancel"},
		{askReview, "ayaw na lang", "cancel"},
		{askReview, "dili una", ""},
		{askReview, "huwag muna", ""},
		{askReview, "sige", ""},
		{askQuantity, "na", ""},
	} {
		c := conversation{step: tc.step, lang: cebuano}
		if got, _ := c.answer(t.Context(), tc.input); got != tc.want {
			t.Errorf("%s: %q became %q, expected %q", tc.step, tc.input, got, tc.want)
		}
	}
}
