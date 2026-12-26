package main

import (
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	choose = func(string, int) int { return 0 }
	os.Exit(m.Run())
}

func TestWordingsKeepMeaning(t *testing.T) {
	format := regexp.MustCompile(`%[dsvi]`)
	command := regexp.MustCompile(`\b[A-Z]{2,}\b`)
	commands := func(s string) []string {
		return slices.Compact(slices.Sorted(slices.Values(command.FindAllString(s, -1))))
	}
	for s, v := range variants {
		if _, ok := translations[s]; !ok {
			t.Errorf("wordings for unknown phrase %q", s)
		}
		if len(v.en) == 0 || len(v.tl) == 0 || len(v.ceb) == 0 {
			t.Errorf("missing wordings for %q", s)
		}
		for _, l := range []language{english, tagalog, cebuano} {
			all := l.wordings(s)
			for i, w := range all {
				if !slices.Equal(format.FindAllString(w, -1), format.FindAllString(all[0], -1)) || !slices.Equal(commands(w), commands(all[0])) {
					t.Errorf("%q does not match %q", w, all[0])
				}
				if slices.Contains(all[:i], w) {
					t.Errorf("repeated wording %q", w)
				}
			}
		}
	}
}

func TestWordingsReadLikeTexts(t *testing.T) {
	for s := range translations {
		for _, l := range []language{english, tagalog, cebuano} {
			for _, w := range l.wordings(s) {
				if strings.ContainsAny(w, "—–―;") {
					t.Errorf("stiff punctuation in %q", w)
				}
			}
		}
	}
}

func TestWordingsDoNotRepeat(t *testing.T) {
	pick := freshChoice()
	seen := map[int]bool{}
	last := -1
	for range 200 {
		n := pick("greeting", 4)
		if n == last || n < 0 || n > 3 {
			t.Fatalf("picked %d after %d", n, last)
		}
		seen[n], last = true, n
	}
	if len(seen) != 4 {
		t.Fatalf("used only %d wordings", len(seen))
	}
}

func TestRemark(t *testing.T) {
	for say, want := range map[string]string{
		"  Ooh, good\ntaste! ":      "Ooh, good taste!",
		"Sige, tingnan natin 🐾":     "Sige, tingnan natin 🐾",
		"Ooh — good pick; love it":  "Ooh, good pick, love it",
		"Sige–tara na -- dali!":     "Sige, tara na, dali!",
		"Chat-chat lang ta —":       "Chat-chat lang ta",
		"It's only $5":              "",
		"Arriving on the 3rd":       "",
		"See https://example.org":   "",
		"Done, I ordered it!":       "",
		"Na-order na!":              "",
		"Okay, CANCELLED na":        "",
		strings.Repeat("woof ", 60): "",
	} {
		if got := remark(say); got != want {
			t.Errorf("%q became %q", say, got)
		}
	}
}

func TestModelSpeaksAsRem(t *testing.T) {
	args := ""
	a := newShoppingAgent("primary", "")
	a.client.Transport = catalogTransport(func(*http.Request) (*http.Response, error) {
		return toolReply(toolCall("amazon_share", args)), nil
	})
	c := conversation{agent: a, token: "member", noticed: true}
	for _, tc := range []struct {
		args string
		step step
		want string
	}{
		{`{"action":"chat","argument":"","say":"Anytime!"}`, "", "Anytime!"},
		{`{"action":"chat","argument":"","say":"Anytime!"}`, askQuantity, "Anytime!\n\nHow many do you want?"},
		{`{"action":"chat","argument":"","say":"I bought it!"}`, askQuantity, "How many do you want?"},
		{`{"action":"cart","argument":"","say":"Let me peek."}`, "", "Let me peek.\n\nYour cart is empty. Send me an Amazon link to add something."},
	} {
		args, c.step = tc.args, tc.step
		if got := c.handle(t.Context(), "you are such a good boy", "id"); got != tc.want {
			t.Errorf("%s gave %q", tc.args, got)
		}
	}
}

func TestOpenQuestionComesBackOnce(t *testing.T) {
	a := newShoppingAgent("primary", "")
	a.client.Transport = catalogTransport(func(*http.Request) (*http.Response, error) {
		return toolReply(toolCall("amazon_share", `{"action":"chat","argument":"","say":"Aw!"}`)), nil
	})
	c := conversation{agent: a, token: "member", noticed: true, step: askQuantity}
	for i, want := range []string{"Aw!\n\nHow many do you want?", "Aw!", "Aw!"} {
		if got := c.handle(t.Context(), "you are such a good boy", "id"); got != want {
			t.Errorf("reply %d was %q", i, got)
		}
	}
	c = conversation{agent: a, token: "member", noticed: true, step: waitPrice, active: "abc"}
	if got := c.handle(t.Context(), "you are such a good boy", "id"); got != "Aw!" {
		t.Errorf("asked %q while waiting for Amazon", got)
	}
}
