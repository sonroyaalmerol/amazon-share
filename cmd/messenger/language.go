package main

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

type language string

const (
	english language = "en"
	tagalog language = "tl"
	cebuano language = "ceb"
)

type phrase struct{ en, tl, ceb string }

var translations = func() map[string]phrase {
	result := map[string]phrase{}
	for _, list := range [][]phrase{phrases, statusPhrases} {
		for _, p := range list {
			result[p.en] = p
		}
	}
	return result
}()

// plainSuffix marks a language whose replies never mention commands.
const plainSuffix = "~"

func (l language) plain() language { return l.base() + plainSuffix }
func (l language) base() language  { return language(strings.TrimSuffix(string(l), plainSuffix)) }

var (
	formatVerb = regexp.MustCompile(`%[dsv]`)
	// commandSentence matches a sentence that tells the member what to type.
	commandSentence = regexp.MustCompile(`(?:[^.!?\n]|\.\S)*\b(?:HELP|CART|ORDERS|STATUS|CANCEL|EDIT|YES|NO|MORE|CHOICES|PRODUCT|ADDRESS|REMOVE|QTY|SET|OPTIONS|BUY|TERMS|CHAT (?:ON|OFF))\b[^.!?\n]*[.!?]*[ ]*`)
)

func withoutCommands(s string) string {
	if !commandSentence.MatchString(s) {
		return s
	}
	return strings.TrimSpace(commandSentence.ReplaceAllString(s, ""))
}

func (l language) format(s string, args ...any) string {
	s = l.text(s)
	// A sentence dropped from the end takes its values with it.
	return fmt.Sprintf(s, args[:min(len(args), len(formatVerb.FindAllString(s, -1)))]...)
}

func (l language) status(s string) string {
	if friendly, ok := statusNames[s]; ok {
		return l.text(friendly)
	}
	return strings.ReplaceAll(s, "_", " ")
}

func detectLanguage(text string, current language) language {
	words := strings.Fields(strings.ToLower(text))
	if len(words) == 0 || privateCommand(words[0]) || words[0] == "asin" || (words[0] == "status" || words[0] == "track") && len(words) < 3 {
		return ""
	}
	tl, ceb, shared, en := 0, 0, 0, 0
	link := false
	for _, word := range words {
		if strings.Contains(word, "/") {
			link = true
			continue
		}
		for _, w := range strings.FieldsFunc(word, func(r rune) bool { return !unicode.IsLetter(r) }) {
			switch w {
			case "tagalog", "filipino", "ano", "anong", "alin", "aling", "saan", "nasaan", "nasan", "magkano", "paano", "bakit", "gaano", "kailan", "paki", "patingin", "pakilagay", "pakidagdag", "pakicheck", "pakitingin", "pakita", "pakibigay", "pakibili", "pakitanong", "pakiadd", "pakiorder", "parating", "nandito", "nasa", "sino", "magandang", "gano", "kailangang", "akin", "natin", "namin", "nyo", "niyo", "nang", "din", "rin", "ganyan", "ngayon", "ngaun", "paadd", "idagdag", "dagdagan", "lagay", "ilagay", "tanggalin", "bili", "bilhin", "lahat", "ito", "itong", "nito", "yan", "iyan", "niyan", "aking", "yung", "nung", "meron", "mayroon", "hindi", "po", "opo", "dalawa", "isa", "tatlo", "presyo", "maganda", "mura":
				tl++
			case "cebuano", "bisaya", "binisaya", "unsa", "unsay", "unsang", "asa", "asay", "diin", "pila", "pilay", "tagpila", "tagpilay", "kanus", "ngano", "nganong", "giunsa", "unsaon", "palihog", "palihug", "kinsa", "gikan", "sulod", "pud", "ni", "nangita", "pwedi", "moabot", "maabot", "kadtong", "kining", "kaning", "ning", "anhi", "nindot", "ipakita", "tanawa", "kuhaa", "ibutang", "idugang", "dugangi", "isud", "palita", "mopalit", "ganahan", "akong", "akoa", "nako", "nimo", "imoha", "imong", "kini", "kadto", "kana", "kani", "ani", "niana", "niini", "ana", "naa", "naay", "dili", "diri", "didto", "ra", "gyud", "jud", "baligya", "duha", "tulo", "kaayo", "kaau", "kabuok", "dli", "unya", "karon", "ug", "og", "saon", "maayong", "barato":
				ceb++
			case "kamusta", "kumusta", "pwede", "puwede", "gusto", "ko", "lang", "wala", "salamat", "nalang":
				shared++
			case "my", "what", "how", "when", "where", "which", "why", "can", "could", "please", "show", "check", "much", "would", "want", "this", "these", "those", "hello", "english", "thanks", "give", "the", "is", "price", "does", "cost", "who", "find", "look", "two", "one", "three", "put", "list":
				en++
			}
		}
	}
	switch {
	case ceb > 0 && ceb >= tl:
		return cebuano
	case tl > 0:
		return tagalog
	case shared > 0 && current == cebuano:
		return cebuano
	case shared > 0:
		return tagalog
	case en > 1 && !link, en > 0 && current != tagalog && current != cebuano:
		return english
	}
	return ""
}

const languageHelp = "🌐 LANGUAGE ENGLISH, LANGUAGE TAGALOG or LANGUAGE CEBUANO"

func (c *conversation) chooseLanguage(ctx context.Context, text string) string {
	previous, locked := c.lang, c.fixed
	var reply string
	cmd, arg, _ := strings.Cut(strings.ToLower(text), " ")
	if cmd == "language" {
		switch strings.TrimSpace(arg) {
		case "auto":
			c.fixed = false
			c.lang = english
			reply = "I'll follow the language of your messages."
		case "english", "en":
			c.fixed = true
			c.lang = english
			reply = "Okay, English it is."
		case "tagalog", "filipino", "tl":
			c.fixed = true
			c.lang = tagalog
			reply = "Sige, Tagalog na tayo."
		case "cebuano", "bisaya", "ceb":
			c.fixed = true
			c.lang = cebuano
			reply = "Sige, Bisaya na ta."
		default:
			return languageHelp
		}
	} else if !c.fixed {
		if l := detectLanguage(text, c.lang); l != "" {
			c.lang = l
		}
	}
	if !c.saveLanguage(ctx, previous, locked) {
		return "I couldn't save the language. Please try again."
	}
	return reply
}

// followLanguage switches to the language of a message, if it is clear.
func (c *conversation) followLanguage(ctx context.Context, text string) {
	previous := c.lang
	if c.fixed {
		return
	}
	if l := detectLanguage(text, c.lang); l != "" {
		c.lang = l
	}
	c.saveLanguage(ctx, previous, false)
}

// saveLanguage keeps a changed language across restarts, or restores it.
func (c *conversation) saveLanguage(ctx context.Context, previous language, locked bool) bool {
	c.product.lang = c.lang
	if c.db != nil && (previous != c.lang || locked != c.fixed) {
		_, err := c.db.ExecContext(ctx, "INSERT OR REPLACE INTO languages VALUES (?, ?, ?)", trackingMember(c.sender, c.token), c.lang, c.fixed)
		if err != nil {
			c.lang, c.fixed, c.product.lang = previous, locked, previous
			return false
		}
	}
	return true
}

func (c *conversation) loadLanguage(ctx context.Context) error {
	err := c.db.QueryRowContext(ctx, "SELECT language, fixed FROM languages WHERE member=?", trackingMember(c.sender, c.token)).Scan(&c.lang, &c.fixed)
	if err == sql.ErrNoRows {
		return nil
	}
	c.product.lang = c.lang
	return err
}

func greeting(text string) bool {
	switch strings.Trim(strings.ToLower(text), " !?,.🐾") {
	case "rem", "hi", "hello", "hey", "hello rem", "hi rem", "hey rem", "kumusta", "kamusta", "kamusta rem", "kumusta rem", "kumusta ka", "kamusta ka", "magandang araw rem", "maayong buntag rem", "maayong gabii rem", "maayong adlaw rem", "maayong buntag", "maayong gabii", "maayong adlaw", "magandang araw", "magandang umaga", "who are you", "sino ka", "kinsa ka":
		return true
	}
	return false
}

const (
	introduction = "Hi! It's Rem, the mini dachshund who does the Amazon orders 🐾"
	hello        = "Hi! It's Rem 🐾"
)

// greet introduces Rem once and keeps later greetings short.
func (c *conversation) greet(ctx context.Context, text string) string {
	line := hello
	if words := plainWords(text); !c.met || words == "who are you" || words == "sino ka" || words == "kinsa ka" {
		line = introduction
	}
	c.met = true
	return joinParts(c.lang.text(line), c.nudge(ctx))
}

func (l language) name() string {
	switch l.base() {
	case tagalog:
		return "Tagalog"
	case cebuano:
		return "Cebuano"
	}
	return "English"
}
