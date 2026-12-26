package main

import (
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

type shoppingIntent struct {
	Action   string `json:"action"`
	Argument string `json:"argument"`
	Say      string `json:"say"`
}

// outcomes are results only the app may report.
var outcomes = regexp.MustCompile(`(?i)\b(?:bought|purchased|ordered|paid|charged|confirmed|cancell?ed|shipped|delivered|refunded|na-?order|na-?deliver|na-?cancel|nabili|binili|napalit|gipalit|nabayaran|nabayran)\b`)

// stiff matches punctuation nobody uses in a chat.
var stiff = regexp.MustCompile(`\s*(?:[—–―;]|\s--?\s|--)[\s—–―;-]*`)

// remark returns the model's own words when they are short and free of facts,
// or nothing. Anything a member could act on must come from the app.
func remark(say string) string {
	say = stiff.ReplaceAllString(strings.Join(strings.Fields(say), " "), ", ")
	say = strings.Trim(say, ", ")
	if utf8.RuneCountInString(say) > 200 || strings.ContainsAny(say, "$/@") || strings.Contains(strings.ToLower(say), "www.") ||
		strings.ContainsFunc(say, func(r rune) bool { return unicode.IsDigit(r) || unicode.IsControl(r) }) || outcomes.MatchString(say) {
		return ""
	}
	return say
}

const (
	listNumber = `[1-9][0-9]{0,3}`
	cartNumber = `(?:[1-9]|10)`
)

var (
	pageArgument      = regexp.MustCompile("^(?:" + listNumber + ")?$")
	quantityArgument  = regexp.MustCompile("^" + cartNumber + "$")
	shoppingArguments = map[string]*regexp.Regexp{
		"asin":      asinPattern,
		"product":   nil,
		"cart":      nil,
		"guide":     nil,
		"chat":      nil,
		"status":    nil,
		"variant":   regexp.MustCompile("^" + listNumber + "$"),
		"recall":    regexp.MustCompile(`^[^\pC]{0,200}$`),
		"variants":  pageArgument,
		"options":   regexp.MustCompile("^" + listNumber + "(?: " + listNumber + ")?$"),
		"pick":      regexp.MustCompile("^(?:0|" + cartNumber + `)(?: [^\pC]{1,512})?$`),
		"each":      regexp.MustCompile("^(?:0|" + cartNumber + ")(?: (?:0|" + cartNumber + ")){1,9}$"),
		"qty":       regexp.MustCompile("^" + cartNumber + " " + cartNumber + "$"),
		"add":       quantityArgument,
		"remove":    quantityArgument,
		"addresses": pageArgument,
		"orders":    pageArgument,
		"delivery":  regexp.MustCompile("^" + cartNumber + " " + listNumber + "$"),
	}
	shoppingActions = slices.Sorted(maps.Keys(shoppingArguments))
)

func (i shoppingIntent) command(input string) (string, bool) {
	pattern, ok := shoppingArguments[i.Action]
	if !ok {
		return "", false
	}
	if pattern == nil {
		if i.Argument != "" {
			return "", false
		}
		return i.Action, true
	}
	arg := i.Argument
	if i.Action == "asin" {
		arg = groundedASIN(input, arg)
	}
	if !pattern.MatchString(arg) {
		return "", false
	}
	if arg == "" {
		return i.Action, true
	}
	return i.Action + " " + arg, true
}

// choices splits a pick argument such as "2 Black | Large".
func (i shoppingIntent) choices() (int, []string) {
	number, rest, _ := strings.Cut(i.Argument, " ")
	quantity, _ := strconv.Atoi(number)
	var choices []string
	for _, choice := range strings.Split(rest, "|") {
		if choice = strings.TrimSpace(choice); choice != "" {
			choices = append(choices, choice)
		}
	}
	return quantity, choices
}

// counts reads an each argument such as "2 0 1".
func (i shoppingIntent) counts() []int {
	var counts []int
	for _, word := range strings.Fields(i.Argument) {
		n, _ := strconv.Atoi(word)
		counts = append(counts, n)
	}
	return counts
}

func groundedASIN(input, arg string) string {
	words := strings.Fields(input)
	if productLink.MatchString(arg) && slices.Contains(words, arg) {
		return productASIN(arg)
	}
	if len(arg) != 10 {
		return ""
	}
	asin := strings.ToUpper(arg)
	for _, word := range words {
		word = strings.Trim(word, `"'()[]<>,.?!`)
		if strings.EqualFold(word, asin) || productASIN(word) == asin {
			return asin
		}
	}
	return ""
}
