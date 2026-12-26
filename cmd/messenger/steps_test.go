package main

import "testing"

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
		if got, _ := c.answer(tc.input); got != tc.want {
			t.Errorf("%s: %q became %q, expected %q", tc.step, tc.input, got, tc.want)
		}
	}
}
