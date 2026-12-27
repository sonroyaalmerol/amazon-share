package main

import (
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
