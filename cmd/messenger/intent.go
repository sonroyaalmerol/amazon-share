package main

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

type shoppingIntent struct {
	Action   string `json:"action"`
	Argument string `json:"argument"`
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
		"status":    nil,
		"variant":   regexp.MustCompile("^" + listNumber + "$"),
		"variants":  pageArgument,
		"options":   regexp.MustCompile("^" + listNumber + "(?: " + listNumber + ")?$"),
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
