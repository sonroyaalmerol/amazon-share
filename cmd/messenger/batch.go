package main

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// maxItems is how many different products one order can hold.
const maxItems = 10

const cartFull = "Your cart is full! 10 different items is all I can carry."

// collect looks up several products and asks about them together. A product
// that is still waiting for its quantity joins them.
func (c *conversation) collect(ctx context.Context, links []string) string {
	if (c.step == askQuantity || c.step == askChoice) && c.product.unavailable() == "" {
		c.enqueue(c.product)
	}
	c.product = productSelection{lang: c.lang}
	c.more = ""
	c.wanted = 0
	c.step = ""
	var notes, broken []string
	full := false
	for i, link := range links {
		asin, direct := strings.CutPrefix(link, "asin ")
		if !direct {
			asin = resolveShortLink(ctx, c.client.Transport, link)
		}
		if asin != "" && slices.ContainsFunc(c.queue, func(s productSelection) bool { return s.Item.ASIN == asin }) {
			continue
		}
		if len(c.queue) >= maxItems {
			full = true
			break
		}
		s := productSelection{lang: c.lang}
		for range 2 {
			if asin != "" && s.Item.ASIN == "" && ctx.Err() == nil {
				s.handle(ctx, c.client, c.token, "asin "+asin)
			}
		}
		switch {
		case s.Item.ASIN == "":
			broken = append(broken, strconv.Itoa(i+1))
		case s.Product.Unsupported != "":
			notes = append(notes, c.lang.format("Sorry, I can't order this one for you: %s", shortTitle(s.Product.Title, 60)))
		default:
			c.enqueue(s)
			c.remember(ctx, "Looked at %s, ASIN %s", shortTitle(s.Product.Title, 90), asin)
		}
	}
	if len(broken) > 0 {
		notes = append(notes, c.lang.format("I couldn't open these links: number %s. Please check them and send them again.", strings.Join(broken, ", ")))
	}
	if full {
		notes = append(notes, c.lang.text(cartFull))
	}
	if len(c.queue) > 0 {
		notes = append(notes, c.next())
	}
	return joinParts(notes...)
}

// enqueue keeps the products that only need a quantity in front, so their
// position is the number the member sees.
func (c *conversation) enqueue(s productSelection) {
	c.queue = append(c.queue, s)
	slices.SortStableFunc(c.queue, func(a, b productSelection) int {
		return strings.Compare(a.group(), b.group())
	})
}

func (s productSelection) group() string {
	if s.unavailable() == "" {
		return "a"
	}
	return "b"
}

// ready counts the waiting products that only need a quantity.
func (c *conversation) ready() int {
	n := 0
	for _, s := range c.queue {
		if s.unavailable() == "" {
			n++
		}
	}
	return n
}

// next asks about the waiting products. The queue must not be empty.
func (c *conversation) next() string {
	if c.ready() > 1 {
		c.product = productSelection{lang: c.lang}
		c.step = askEach
		return c.each()
	}
	c.focus(0)
	c.photos = []photo{{url: c.product.Product.photo()}}
	if c.product.unavailable() == "" {
		c.step = askQuantity
	}
	return c.product.summary()
}

// focus takes one product out of the queue to talk about it alone.
func (c *conversation) focus(i int) {
	c.product = c.queue[i]
	c.product.lang = c.lang
	c.queue = slices.Delete(c.queue, i, i+1)
	c.step = ""
}

func (c *conversation) each() string {
	var b strings.Builder
	b.WriteString(c.lang.text("Here's what I found:"))
	c.photos = nil
	n := c.ready()
	styles := 0
	for i, s := range c.queue[:n] {
		fmt.Fprintf(&b, "\n%d. %s", i+1, shortTitle(s.Product.Title, 60))
		if v := choiceLabel(s.Item.Variant); v != "" {
			b.WriteString(" (" + v + ")")
		}
		if s.Product.Price != "" {
			b.WriteString(" · " + s.Product.Price)
		}
		if styles == 0 && len(s.Product.Variants) > 1 {
			styles = i + 1
		}
		c.photos = append(c.photos, photo{s.Product.photo(), i + 1})
	}
	b.WriteString("\n\n" + c.lang.format("How many of each? Reply 1 for one of each, or send a number for each item, like %s. Use 0 to skip one.", exampleCounts(n)))
	if styles > 0 {
		b.WriteString("\n" + c.lang.format("Want another color, size or style? Reply CHOICES %d.", styles))
	}
	return b.String()
}

func exampleCounts(n int) string {
	return "2" + strings.Repeat(" 1", n-1)
}

// answerEach reads a reply to the question about several products.
func (c *conversation) answerEach(ctx context.Context, text, messageID string) (string, bool) {
	if c.step != askEach {
		return "", false
	}
	plain := plainWords(text)
	if short := casualWords(plain); saysYes(short) {
		return c.addEach(ctx, []int{1}, messageID), true
	} else if saysNo(short) || saysLater(short) {
		return c.skipEach(ctx), true
	}
	words := strings.FieldsFunc(plain, func(r rune) bool { return r == ' ' || r == ',' || r == '/' || r == '+' || r == '&' })
	if len(words) > 0 && asksChoices(words[0]) && len(words) <= 2 {
		return c.chooseEach(ctx, words[1:]), true
	}
	if len(words) > 1 && (words[0] == "add" || words[0] == "buy" && !buyCode.MatchString(plain)) {
		words = words[1:]
	}
	var counts []int
	for _, word := range words {
		word = strings.TrimSuffix(strings.Trim(word, ".!"), "x")
		word = strings.TrimPrefix(strings.TrimPrefix(strings.TrimPrefix(word, "tig"), "tag"), "-")
		if casualWords(word+" lang") == word+" lang" {
			continue // Only a particle such as "lang" or "pcs".
		}
		switch word {
		case "", "each", "all", "of", "and", "at", "ug", "og", "tanan", "lahat", "bawat", "kada":
			continue
		}
		n, err := strconv.Atoi(word)
		if err != nil {
			var ok bool
			if n, ok = numberWords[word]; !ok {
				return "", false
			}
		}
		counts = append(counts, n)
	}
	if len(counts) == 0 {
		return "", false
	}
	return c.addEach(ctx, counts, messageID), true
}

func (c *conversation) skipEach(ctx context.Context) string {
	c.queue = slices.Delete(c.queue, 0, c.ready())
	c.step = ""
	reply := c.lang.text("Okay, I won't add those.")
	if len(c.queue) > 0 || len(c.draft.Items) > 0 {
		reply += "\n\n" + c.question(ctx)
	}
	return reply
}

func (c *conversation) chooseEach(ctx context.Context, arg []string) string {
	var styled []int
	for i, s := range c.queue[:c.ready()] {
		if len(s.Product.Variants) > 1 {
			styled = append(styled, i+1)
		}
	}
	n := 0
	if len(arg) > 0 {
		n, _ = strconv.Atoi(arg[0])
	} else if len(styled) == 1 {
		n = styled[0]
	}
	switch {
	case len(styled) == 0:
		return c.lang.text("These come in only one style.")
	case !slices.Contains(styled, n):
		return c.lang.format("Which item? You can get other choices for number %s. For example, reply CHOICES %d.", numberList(styled), styled[0])
	}
	c.focus(n - 1)
	return c.direct(ctx, "variants", "")
}

// addEach puts the listed products in the cart. One number counts for all.
func (c *conversation) addEach(ctx context.Context, counts []int, messageID string) string {
	n := c.ready()
	if len(counts) == 1 {
		counts = slices.Repeat(counts, n)
	}
	if len(counts) != n {
		return c.lang.format("I need one number for each of the %d items, like %s. Use 0 to skip one.", n, exampleCounts(n))
	}
	wanted := 0
	for i, count := range counts {
		if count == 0 {
			continue
		}
		s := c.queue[i]
		s.lang = c.lang
		if problem := s.check(count); problem != "" {
			return shortTitle(s.Product.Title, 60) + ": " + problem
		}
		wanted++
	}
	if wanted == 0 {
		return c.skipEach(ctx)
	}
	if reply := c.reopen(ctx); reply != "" {
		if c.step == waitPrice {
			c.queue = nil // The member is asked to send the links again.
		} else {
			c.step = askEach
		}
		return reply
	}
	added := 0
	for i, count := range counts {
		asin := c.queue[i].Item.ASIN
		if count > 0 && !slices.ContainsFunc(c.draft.Items, func(l line) bool { return l.ASIN == asin }) {
			added++
		}
	}
	if len(c.draft.Items)+added > maxItems {
		return c.lang.text(cartFull) + " " + c.lang.format("I need one number for each of the %d items, like %s. Use 0 to skip one.", n, exampleCounts(n))
	}
	ack := c.lang.text("Got it, I'm adding these:")
	for i, count := range counts {
		if count > 0 {
			s := c.queue[i]
			c.put(s, count)
			c.rememberItem(ctx, s, count)
			ack += "\n• " + line{s.Item, count}.describe(s.Product.Title)
		}
	}
	c.queue = slices.Delete(c.queue, 0, n)
	return c.proceed(ctx, ack, "\n\n", messageID)
}

// waitingProducts describes the queue to the shopping model.
func (c *conversation) waitingProducts() string {
	if c.step != askEach {
		return ""
	}
	var b strings.Builder
	b.WriteString(" Listed products waiting for quantities:")
	for i, s := range c.queue[:c.ready()] {
		fmt.Fprintf(&b, " %d. %q", i+1, shortTitle(s.Product.Title, 90))
	}
	return b.String()
}
