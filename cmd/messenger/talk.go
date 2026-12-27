package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	maxSteps  = 10
	maxTalk   = 2 * time.Minute
	maxResult = 16 << 10
)

// turn is what one message leads to. The app shows the list and the review
// itself, and final replaces the model's words.
type turn struct {
	text, messageID     string
	list, review, final string
	private, forgotten  bool
	pressed             bool
}

// natural reports whether the model handles this member's messages.
func (c *conversation) natural() bool { return c.agent != nil && !c.chatOff && c.token != "" }

// plainly runs work with replies that never mention commands.
func (c *conversation) plainly(work func()) {
	c.lang = c.lang.plain()
	c.product.lang = c.lang
	defer func() {
		c.lang = c.lang.base()
		c.product.lang = c.lang
	}()
	work()
}

// converse lets the model work on a message with tools until it has an answer.
// It returns false when the model is unavailable and nothing was done.
func (c *conversation) converse(ctx context.Context, text, messageID string) (reply string, ok bool) {
	if c.chatSession == "" {
		c.chatSession = rand.Text()
	}
	c.plainly(func() { reply, ok = c.work(ctx, text, messageID) })
	if ok && !c.noticed && c.setChat(ctx, c.chatOff) {
		reply = joinParts(reply, c.lang.text(aiNotice))
	}
	return reply, ok
}

func (c *conversation) work(ctx context.Context, text, messageID string) (string, bool) {
	words := strings.Fields(text)
	for i, word := range words {
		if asin := productASIN(strings.Trim(word, `"'()[]<>,.!`)); asin != "" {
			words[i] = "Amazon item " + asin // Drops tracking data from the link.
		}
	}
	text = strings.Join(words, " ")
	t := &turn{text: text, messageID: messageID}
	c.history.begin(time.Now())
	before := len(c.history.entries)
	c.history.add("user", chatMessage("user", c.redact(c.state())+"\n\nMember's message: "+text))
	start := time.Now()
	var said modelReply
	for step := range maxSteps {
		answer, err := c.agent.complete(ctx, c.history.messages(), shoppingTools, c.chatSession)
		if err != nil {
			fmt.Fprintln(os.Stderr, "Shopping chat failed:", err)
			if step == 0 && before > 0 && (err == httpError(400) || err == httpError(422)) {
				// The provider rejects something in the history, so start over.
				c.history.entries, before = c.history.entries[before:], 0
				answer, err = c.agent.complete(ctx, c.history.messages(), shoppingTools, c.chatSession)
			}
			if err != nil && step == 0 {
				c.history.entries = c.history.entries[:before]
				return "", false
			}
			if err != nil {
				break
			}
		}
		if len(answer.Calls) == 0 && !t.pressed && c.step != waitPrice && promises.MatchString(answer.Content) {
			// Nothing happens after this reply, so a promise would be empty.
			t.pressed = true
			c.history.add("assistant", answer.message(answer.Content))
			c.history.add("user", chatMessage("user", unkept))
			continue
		}
		if len(answer.Calls) == 0 {
			said = answer
			said.Content = tidy(answer.Content)
			break
		}
		c.history.add("assistant", answer.message(answer.Content))
		for _, call := range answer.Calls {
			result := c.redact(c.use(ctx, t, call))
			if len(result) > maxResult {
				result = strings.ToValidUTF8(result[:maxResult], "") + "\n(cut off)"
			}
			data, _ := json.Marshal(map[string]string{"role": "tool", "tool_call_id": call.ID, "content": result}) // Strings always encode.
			c.history.add("tool", data)
		}
		if t.final != "" || time.Since(start) > maxTalk {
			break
		}
	}
	return c.finish(ctx, t, said), true
}

// finish puts the reply together from the model's words and what the app shows.
func (c *conversation) finish(ctx context.Context, t *turn, said modelReply) string {
	words := c.ownWords(said.Content)
	if t.forgotten {
		c.history = history{}
		return t.final
	}
	if c.reviewed == nil {
		t.review = "" // Changed again after it was read.
	}
	shown := joinParts(c.redact(t.list), c.redact(t.review))
	reply := joinParts(words, shown)
	switch {
	case t.final != "":
		reply = c.redact(t.final)
	case reply == "":
		// The model stopped halfway. Say so and show where things stand.
		reply = c.redact(joinParts(c.lang.text(unavailable), c.nudge(ctx)))
	case words != "" && t.review == "" && c.reviewed != nil && outcomes.MatchString(words):
		reply = joinParts(reply, c.lang.text(notBoughtYet))
	}
	told := reply
	if shown != "" && t.final == "" {
		told = joinParts(words, shownByApp+"\n"+shown)
	}
	c.history.say(told, said)
	if !t.private && len(strings.Fields(t.text)) > 2 {
		c.remember(ctx, "Member wrote: %s", t.text)
	}
	return c.reveal(reply)
}

const unkept = "[App] The member has not seen that message. It promises something, but no tool runs after your answer. Call the tools you need now, then answer with the result. If nothing is needed, answer again without the promise."

// promises matches announcements of work, such as "let me check, one sec".
var promises = regexp.MustCompile(`(?i)\b(?:one sec|just a sec|one moment|hold on|(?:let me|i'll|i’ll|i will|i'm going to) (?:just |quickly |go |now )*(?:check|get|grab|look|load|find|fetch|pull|add|see|do|review|calculate|sum|open|buy|order|place|cancel|change|update|remove)|sandali|saglit|kadiyot|titingnan ko|iche-?check ko|kukunin ko|tan-awon nako|i-?check nako|kuhaon nako)\b`)

// outcomes are words for a finished or promised purchase, outside of questions.
// While an order still waits for a yes they get a reminder that it is not bought.
var outcomes = regexp.MustCompile(`(?i)\b(?:bought|purchased|ordered|paid|buying|placing|(?:i'll|i will|i’ll|let me) (?:buy|order|place)|na-?order|nabili|binili|bibilhin ko|napalit|gipalit|paliton nako|paliton ko|nabayaran|nabayran)\b[^?.!\n]*(?:[.!\n]|$)`)

// shownByApp marks what the app wrote in the history. Members never see it.
const shownByApp = "[Shown by the app]"

const notBoughtYet = "Just so you know, the order waiting for your answer isn't bought yet."

var (
	minus       = regexp.MustCompile(`(\d) - (\$?\d)`)
	numberRange = regexp.MustCompile(`(\d)[ \t]*[–—][ \t]*(\d)`)
	// stiff matches punctuation nobody uses in a chat.
	stiff = regexp.MustCompile(`[ \t]*(?:[—–―;]|[ \t]--?[ \t]|--)[ \t—–―;-]*`)
)

// tidy makes the model's words read like a Messenger text.
func tidy(text string) string {
	text = strings.ReplaceAll(strings.TrimSpace(text), "**", "*")
	lines := strings.Split(minus.ReplaceAllString(numberRange.ReplaceAllString(text, "$1 to $2"), "$1 − $2"), "\n")
	for i, line := range lines {
		line = strings.TrimSpace(strings.TrimLeft(line, "# \t"))
		if rest, ok := strings.CutPrefix(line, "- "); ok {
			line = "• " + rest
		}
		lines[i] = strings.TrimSuffix(stiff.ReplaceAllString(line, ", "), ", ")
	}
	return strings.Join(lines, "\n")
}

var placeholder = regexp.MustCompile(`\[address (\d+)\]`)

// knowPlaces keeps the saved addresses of orders on this side. The model gets
// placeholders for them.
func (c *conversation) knowPlaces(orders ...order) {
	for _, o := range orders {
		places := o.Matches
		if o.Quote != nil && o.Address != "" {
			places = append(slices.Clone(places), o.Address)
		}
		for _, place := range places {
			if !slices.Contains(c.places, place) {
				c.places = append(c.places, place)
			}
		}
	}
}

func (c *conversation) redact(text string) string {
	order := make([]int, len(c.places))
	for i := range order {
		order[i] = i
	}
	// Longest first, in case one address is part of another.
	slices.SortStableFunc(order, func(a, b int) int { return len(c.places[b]) - len(c.places[a]) })
	for _, i := range order {
		text = strings.ReplaceAll(text, c.places[i], fmt.Sprintf("[address %d]", i+1))
	}
	if c.card != "" {
		text = strings.ReplaceAll(text, c.lang.format("Card ending in %s", c.card), c.lang.format("Card ending in %s", "[card]"))
	}
	return text
}

func (c *conversation) place(text string) string {
	if m := placeholder.FindStringSubmatch(text); m != nil {
		if n, _ := strconv.Atoi(m[1]); n > 0 && n <= len(c.places) {
			return c.places[n-1]
		}
	}
	return ""
}

func (c *conversation) reveal(text string) string {
	text = placeholder.ReplaceAllStringFunc(text, func(s string) string {
		if place := c.place(s); place != "" {
			return place
		}
		return s
	})
	if c.card != "" {
		text = strings.ReplaceAll(text, "[card]", c.card)
	}
	return text
}

// ownWords drops an order review or list the model wrote itself. Only the app
// shows those, with the real numbers.
func (c *conversation) ownWords(text string) string {
	for _, l := range []language{english, tagalog, cebuano} {
		for _, heading := range []string{"Here's your order:", "TOTAL: %s Canadian"} {
			heading, _, _ = strings.Cut(l.plain().text(heading), "%s")
			if i := strings.Index(text, heading); i >= 0 {
				text = text[:i]
			}
		}
	}
	text, _, _ = strings.Cut(text, shownByApp)
	return strings.TrimRight(text, " \n*")
}

// heard notes a message the app sent on its own, such as an order update.
func (c *conversation) heard(text string) {
	if c.natural() {
		c.plainly(func() { c.history.say(shownByApp+"\n"+c.redact(text), modelReply{}) })
	}
}

// delivered marks the order under review as seen. A yes written before that
// moment cannot be about it.
func (c *conversation) delivered() {
	if c.reviewed != nil && c.reviewed.ID != c.seen {
		c.seen, c.seenAt = c.reviewed.ID, time.Now()
	}
}

func (c *conversation) state() string {
	var b strings.Builder
	fmt.Fprintf(&b, "[State] Now: %s. Reply language: %s.", time.Now().Format("Monday, January 2, 2006 15:04"), c.lang.name())
	if c.fixed {
		b.WriteString(" The member chose this language.")
	}
	if p := c.product.Product; p.ASIN != "" {
		fmt.Fprintf(&b, "\nProduct being discussed: %q, ASIN %s, selected %q, price %s.", shortTitle(p.Title, 90), p.ASIN, choiceLabel(c.product.Item.Variant), p.Price)
	}
	if n := c.ready(); n > 0 {
		b.WriteString("\nListed products waiting for quantities:")
		for i, s := range c.queue[:n] {
			fmt.Fprintf(&b, " %d. %q (ASIN %s).", i+1, shortTitle(s.Product.Title, 90), s.Item.ASIN)
		}
	}
	if len(c.draft.Items) == 0 {
		b.WriteString("\nCart: empty.")
	} else {
		b.WriteString("\nCart, not bought:")
		for i, l := range c.draft.Items {
			fmt.Fprintf(&b, " %d. %s (ASIN %s).", i+1, l.describe(c.titles[l.ASIN]), l.ASIN)
		}
	}
	switch {
	case c.draft.Address == "":
	case c.assumed:
		fmt.Fprintf(&b, "\nSuggested address, same as last time, not agreed yet: %s", c.draft.Address)
	default:
		fmt.Fprintf(&b, "\nAddress: %s", c.draft.Address)
	}
	switch {
	case c.reviewed != nil && c.live:
		fmt.Fprintf(&b, "\nAn order was shown for review, total %s, and waits for the member's yes. Not bought yet.", money(c.reviewed.Total))
	case c.reviewed != nil:
		fmt.Fprintf(&b, "\nAn order was shown for review, total %s. Buying is turned off, so this is only practice.", money(c.reviewed.Total))
	case c.editing != "":
		b.WriteString("\nThe order is being changed. Use get_total once the changes are done.")
	case c.active != "" && c.step == waitPrice:
		b.WriteString("\nWaiting for Amazon's total. The app sends the review when it is ready.")
	case c.active != "":
		b.WriteString("\nAn order is open. Use review_order to see it.")
	}
	b.WriteString("\nPast orders: not loaded here, call get_orders.")
	return b.String()
}
