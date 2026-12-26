package main

import (
	"context"
	"regexp"
	"strconv"
	"strings"
)

type step string

const (
	askQuantity step = "quantity"
	askEach     step = "how many of each listed product"
	askChoice   step = "choice"
	askAddress  step = "address"
	askPrice    step = "price"
	askSame     step = "same address as last time"
	askReview   step = "review"
	askOrder    step = "order"
	askResume   step = "resume"
	waitPrice   step = "none, waiting for Amazon's total"
)

const (
	hintNumber = "Sorry, which one? Just reply with a number, like 1."
	hintYes    = "Was that a YES or NO?"
)

var stepHints = map[step]string{
	askQuantity: hintNumber,
	askEach:     "How many of each? One number per item, in order. Use 0 to skip one.",
	askChoice:   hintNumber,
	askOrder:    hintNumber,
	askPrice:    hintYes,
	askSame:     hintYes,
	askResume:   hintYes,
	askAddress:  "Who is it for, or what street? I'll find the saved address on Amazon.",
	askReview:   "Reply STATUS to see your order again, or CANCEL to stop.",
}

var shoppingCommands = map[string]bool{
	"asin": true, "product": true, "variants": true, "variant": true, "options": true, "set": true, "accept": true,
	"orders": true, "addresses": true, "address": true, "status": true, "track": true, "confirm": true, "delivery": true,
	"cancel": true, "edit": true, "cart": true, "checkout": true, "add": true, "buy": true, "remove": true, "qty": true,
}

var (
	buyCode     = regexp.MustCompile(`^buy (\d{4})$`)
	numberWords = map[string]int{
		"one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
		"isa": 1, "dalawa": 2, "tatlo": 3, "apat": 4, "lima": 5,
		"usa": 1, "duha": 2, "tulo": 3, "upat": 4,
	}
)

// nudge repeats only the open question, without the whole cart or product. It
// is empty when Rem is the one who has to come back with something.
func (c *conversation) nudge(ctx context.Context) string {
	c.nudged = c.step
	switch c.step {
	case askQuantity:
		return c.lang.text("How many do you want?")
	case askEach:
		return c.each()
	case askChoice:
		return c.lang.text("Which one do you want?") + " " + c.lang.text("Just send me the number.")
	case askAddress:
		return c.lang.text("Where should I send it? Just the name or street is fine, I'll find the saved address on Amazon.")
	case askSame:
		return c.lang.format("Same address as last time?\n%s", c.draft.Address)
	case askPrice:
		return c.lang.text("Want me to check the total with tax and delivery? Nothing gets bought yet.\nOr send another link if there's more to add.")
	case askOrder:
		return c.lang.text(stepHints[c.step])
	case askReview:
		if c.reviewed != nil {
			return c.howToBuy() + "\n" + c.lang.text("To change the items, reply EDIT. To stop, reply CANCEL.")
		}
		return c.lang.text(stepHints[c.step])
	case askResume:
		return c.status(ctx, "")
	case waitPrice:
		return ""
	}
	return c.guide(ctx)
}

func plainWords(text string) string {
	return strings.Trim(strings.ToLower(strings.Join(strings.Fields(text), " ")), " .,!?🐾")
}

// casualWords drops the particles people add to short answers, so "duha lang" is "duha".
func casualWords(words string) string {
	var kept []string
	for _, word := range strings.Fields(words) {
		switch strings.Trim(word, ".,!?") {
		case "lang", "lng", "ra", "na", "nalang", "nlng", "po", "please", "pls", "palihug", "rem", "ka", "kabuok", "buok", "piraso", "pcs", "pc":
		default:
			kept = append(kept, word)
		}
	}
	if len(kept) == 0 {
		return words
	}
	return strings.Trim(strings.Join(kept, " "), " .,!?")
}

func saysYes(words string) bool {
	switch words {
	case "yes", "y", "yeah", "yep", "yup", "ok", "okay", "oks", "sure", "go", "oo", "opo", "sige", "cge", "sge", "sige go", "oo sige", "gusto ko", "gusto nako":
		return true
	}
	return false
}

func saysNo(words string) bool {
	switch words {
	case "no", "n", "nope", "no thanks", "no thank you", "nah", "hindi", "di", "'di", "dili", "dli", "ayaw", "ayaw ko", "huwag", "wag":
		return true
	}
	return false
}

// saysLater means "not yet", which must not cancel an order under review.
func saysLater(words string) bool {
	switch words {
	case "later", "not yet", "ayaw sa", "ayaw una", "dili sa", "dili una", "huwag muna", "wag muna", "hindi muna", "di muna", "mamaya", "unya", "unya ra":
		return true
	}
	return false
}

func asksChoices(words string) bool {
	switch words {
	case "choices", "choice", "options", "option", "colors", "colours", "color", "colour", "sizes", "size", "styles", "style", "kulay", "kolor", "pagpipilian", "kapilian":
		return true
	}
	return false
}

// chatter means a reply that is clearly not an address.
func chatter(words string) bool {
	switch words {
	case "thanks", "thank you", "ty", "salamat", "wait", "hold on", "teka", "kadiyot", "nice", "cool", "haha", "lol", "nevermind", "never mind", "stop", "i don't know", "idk", "ambot", "ewan":
		return true
	}
	if words == "" || strings.ContainsAny(words, "0123456789") {
		return false
	}
	list := strings.Fields(words)
	switch list[0] {
	case "sa", "kay", "kang", "para", "to", "at", "for":
		return len(list) > 7
	case "what", "how", "can", "could", "i", "do", "does", "is", "why", "when", "actually", "change", "make", "let", "wait", "unsa", "unsay", "pila", "ngano", "ano", "paano", "bakit", "ilan", "magkano", "pwede", "puwede", "katong", "kanang", "yung", "gusto", "ganahan":
		return true
	}
	return len(list) > 4
}

func typedAddress(text string) bool {
	plain := plainWords(text)
	short := casualWords(plain)
	if len(plain) < 3 || strings.Contains(text, "?") || strings.Contains(text, "/") || greeting(text) || chatter(plain) || chatter(short) ||
		saysYes(short) || saysNo(short) || saysLater(short) || numberWords[short] > 0 {
		return false
	}
	switch short {
	case "more", "dugang", "iba pa", "uban pa":
		return false
	}
	if _, err := strconv.Atoi(short); err == nil {
		return false
	}
	words := strings.Fields(plain)
	switch words[0] {
	case "ask", "chat", "language", "help", "ping":
		return false
	}
	return !shoppingCommands[words[0]]
}

func (c *conversation) answer(ctx context.Context, text string) (command, reply string) {
	plain := plainWords(text)
	words := casualWords(plain)
	n, err := strconv.Atoi(words)
	number := err == nil
	if value, ok := numberWords[words]; ok {
		n, number = value, true
	}
	if m := buyCode.FindStringSubmatch(plain); m != nil {
		return "confirm " + m[1], ""
	}
	switch {
	case words == "address":
		return "addresses", ""
	case (words == "more" || words == "dugang" || words == "iba pa" || words == "uban pa") && c.more != "":
		return c.more, ""
	case asksChoices(words) && len(c.product.Product.Variants) > 0:
		return "variants", ""
	case words == "cancel" || words == "cart" || words == "orders" || words == "status":
		return words, ""
	}
	switch c.step {
	case askQuantity:
		switch {
		case number:
			return "add " + strconv.Itoa(n), ""
		case saysYes(words):
			return "add 1", ""
		case saysNo(words) || saysLater(words):
			c.step = ""
			c.product = productSelection{lang: c.lang}
			if len(c.queue) > 0 {
				return "", c.lang.text("Okay, skipping that one.") + "\n\n" + c.question(ctx)
			}
			return "", c.lang.text("Okay, I won't add it. Send me another link any time.")
		}
	case askChoice:
		switch {
		case number:
			return "variant " + strconv.Itoa(n), ""
		case saysNo(words):
			return "product", ""
		}
	case askAddress:
		switch {
		case number:
			return "address " + strconv.Itoa(n), ""
		case saysYes(words) && len(c.addresses) == 1:
			return "address 1", ""
		}
	case askSame:
		switch {
		case saysYes(words) || words == "same" || words == "mao ra gihapon" || words == "ganun pa rin":
			return "checkout", ""
		case saysNo(words):
			return "addresses", ""
		case saysLater(words):
			c.step = ""
			return "", c.lang.text("Okay, nothing was bought. Your cart is saved. Reply CART when you're ready.")
		}
	case askPrice:
		switch {
		case saysYes(words):
			return "checkout", ""
		case saysNo(words) || saysLater(words):
			c.step = ""
			return "", c.lang.text("Okay, nothing was bought. Your cart is saved. Reply CART when you're ready.")
		}
	case askResume, waitPrice:
		switch {
		case saysYes(words):
			return "status", ""
		case saysNo(words) || saysLater(words):
			c.step = ""
			return "", c.lang.text("Okay. Reply STATUS when you want to see it.")
		}
	case askOrder:
		if number && n > 0 && n <= len(c.orders) {
			return "status " + c.orders[n-1], ""
		}
	case askReview:
		switch {
		case number && n > 0 && n <= len(c.deliveries):
			return c.deliveries[n-1], ""
		case saysNo(words):
			return "cancel", ""
		case (saysYes(words) || words == "buy") && c.reviewed != nil:
			return "", c.howToBuy()
		}
	}
	return "", ""
}
